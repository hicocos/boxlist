package handles

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/task"
	"github.com/OpenListTeam/tache"
	"github.com/gin-gonic/gin"
)

type retryTestTask struct{ task.TaskExtension }

func (*retryTestTask) GetName() string   { return "test" }
func (*retryTestTask) GetStatus() string { return "" }
func (*retryTestTask) Run() error        { return nil }

func TestTaskRetryEligibility(t *testing.T) {
	old := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = old })
	user := &model.User{ID: 1, Username: "owner"}
	m := tache.NewManager[*retryTestTask](tache.WithRunning(false))
	add := func(id string, state tache.State) *retryTestTask {
		tsk := &retryTestTask{}
		tsk.Creator = user
		tsk.ID, tsk.State = id, state
		m.Add(tsk)
		return tsk
	}
	pending := add("pending", tache.StatePending)
	success := add("success", tache.StateSucceeded)
	failed := add("failed", tache.StateFailed)
	canceled := add("canceled", tache.StateCanceled)
	if getTaskInfo(success).Progress != 100 || getTaskInfo(pending).Progress != 0 {
		t.Fatal("only completed tasks should default to 100 percent")
	}
	if getTaskInfo(pending).CanRetry || getTaskInfo(success).CanRetry || !getTaskInfo(failed).CanRetry || getTaskInfo(canceled).CanRetry {
		t.Fatal("retry eligibility does not match server policy")
	}
	r := gin.New()
	taskRoute(r.Group("/test"), m)
	call := func(url, body string, want int) map[string]string {
		t.Helper()
		w := httptest.NewRecorder()
		ctx := context.WithValue(t.Context(), conf.UserKey, user)
		req := httptest.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var response struct {
			Code int
			Data map[string]string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Code != want {
			t.Fatalf("%s: got %s, expected %d", url, w.Body.String(), want)
		}
		return response.Data
	}
	system := add("system", tache.StateFailed)
	system.Creator = nil
	if !taskVisibleTo(system, true, user.ID) || getTaskInfo(system).CreatorRole != -1 {
		t.Fatal("administrator cannot view an ownerless task")
	}
	call("/test/retry?tid=system", "{}", 404)
	if call("/test/delete_some", `["system"]`, 200)["system"] != "task not found" {
		t.Fatal("a regular user could remove an ownerless task")
	}
	call("/test/retry?tid=pending", "{}", 409)
	call("/test/retry?tid=success", "{}", 409)
	failures := call("/test/retry_some", `["pending","success","failed","canceled"]`, 200)
	if len(failures) != 3 || failures["failed"] != "" || pending.State != tache.StatePending || success.State != tache.StateSucceeded || canceled.State != tache.StateCanceled || failed.State != tache.StateWaitingRetry {
		t.Fatalf("mixed retry affected the wrong tasks: %v", failures)
	}
	call("/test/retry?tid=failed", "{}", 409)
	call("/test/delete?tid=pending", "{}", 409)
	failures = call("/test/delete_some", `["success","failed"]`, 200)
	if len(failures) != 1 || failures["failed"] == "" {
		t.Fatal("removing history also affected a task queued for retry")
	}
	if _, ok := m.GetByID("success"); ok {
		t.Fatal("completed task was not removed")
	}
	conf.Conf.Tasks.AllowRetryCanceled = true
	call("/test/retry?tid=canceled", "{}", 200)
	if canceled.State != tache.StateWaitingRetry {
		t.Fatal("configured retry was ignored")
	}
	remove := &fs.RemoveTask{}
	remove.State = tache.StateFailed
	upload := &fs.UploadTask{}
	upload.State = tache.StateFailed
	if canRetryTask(remove) || canRetryTask(upload) {
		t.Fatal("non-replayable tasks must not be retried")
	}
}

func TestArchiveTaskName(t *testing.T) {
	tsk := &fs.ArchiveDownloadTask{}
	tsk.SrcStorageMp, tsk.SrcActualPath = "/disk", "/album.zip"
	tsk.DstStorageMp, tsk.DstActualPath = "/disk", "/output"
	tsk.Password, tsk.InnerPath = "private password", "/"
	if got := getTaskInfo(tsk).Name; got != "decompress [/disk](/album.zip)[/] to [/disk](/output)" {
		t.Fatal("archive task name must contain only source, member and destination")
	}
}

type pageTestTask struct {
	retryTestTask
	statusReads *int
}

func (t *pageTestTask) GetName() string { return "move " + t.ID }
func (t *pageTestTask) GetStatus() string {
	*t.statusReads++
	return strings.Repeat("x", 1024)
}

func TestTaskListPages(t *testing.T) {
	old := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = old })
	user := &model.User{ID: 1, Username: "owner"}
	other := &model.User{ID: 2, Username: "other"}
	m := tache.NewManager[*pageTestTask](tache.WithRunning(false))
	reads := 0
	add := func(id string, owner *model.User, state tache.State) *pageTestTask {
		task := &pageTestTask{statusReads: &reads}
		task.ID, task.Creator, task.State = id, owner, state
		m.Add(task)
		return task
	}
	for i := range 2001 {
		add(fmt.Sprintf("img-%04d", i), user, tache.StateSucceeded)
	}
	add("img-0000b", other, tache.StateSucceeded)
	add("img-0000c", nil, tache.StateSucceeded)
	add("err", user, tache.StateFailed)
	a := add("aaa", user, tache.StatePending)
	z := add("zzz", user, tache.StatePending)
	z.State = tache.StateRunning
	a.SetProgress(20)
	z.SetProgress(10)
	r := gin.New()
	taskRoute(r.Group("/test"), m)
	get := func(path string, code int, out any) {
		t.Helper()
		ctx := context.WithValue(t.Context(), conf.UserKey, user)
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, "GET", "/test/"+path, nil)
		r.ServeHTTP(w, req)
		var response struct {
			Code int
			Data json.RawMessage
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Code != code {
			t.Fatalf("%s: code %d, want %d (%v)", path, response.Code, code, err)
		}
		if out != nil {
			if err := json.Unmarshal(response.Data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var page taskPage
	get("done?page=2&per_page=20", 200, &page)
	if page.Total != 2002 || page.Succeeded != 2001 || page.Failed != 1 || len(page.Content) != 20 || page.Content[0].ID != "img-0019" || reads != 20 {
		t.Fatalf("wrong page or read off-page details: %d, %d, %s, %d", page.Total, len(page.Content), page.Content[0].ID, reads)
	}
	get("done?page=2147483647&reverse=true", 200, &page)
	if page.Page != 101 || len(page.Content) != 2 || page.Content[1].ID != "err" {
		t.Fatal("last page or reverse order incorrect")
	}
	get("undone?page=1&per_page=1", 200, &page)
	if page.Total != 2 || page.DoneTotal != 2002 || page.Content[0].ID != "zzz" {
		t.Fatal("running priority or completed count incorrect")
	}
	get("undone?page=1&order_by=progress", 200, &page)
	if page.Content[0].ID != "aaa" {
		t.Fatal("progress order incorrect")
	}
	var legacy []TaskInfo
	get("undone", 200, &legacy)
	if len(legacy) != 2 {
		t.Fatal("old API lost its array response")
	}
	user.Role = model.ADMIN
	get("done?page=1&filter=img-000", 200, &page)
	if page.Total != 12 || page.Failed != 0 {
		t.Fatal("admin filter incorrect")
	}
	get("done?page=1&mine=true&filter=img-000", 200, &page)
	if page.Total != 10 {
		t.Fatal("mine included other users or ownerless tasks")
	}
	reads = 0
	var selected map[string]bool
	get("done?page=1&mine=true&filter=img-00&select=succeeded", 200, &selected)
	if len(selected) != 100 || reads != 0 {
		t.Fatalf("filtered batch included %d IDs, %d detail reads", len(selected), reads)
	}
	selected = nil
	get("done?page=1&select=failed", 200, &selected)
	if len(selected) != 1 || !selected["err"] {
		t.Fatal("failed selection incorrect")
	}
	get("done?page=1&filter=%5B", 422, nil)
	get("done?page=1&per_page=999999", 400, nil)
	get("done?page=1&select=invalid", 400, nil)
	get("done?page=1&filter=nomatch", 200, &page)
	if page.Total != 0 || len(page.Content) != 0 || page.Page != 1 {
		t.Fatal("empty filter result incorrect")
	}
}
