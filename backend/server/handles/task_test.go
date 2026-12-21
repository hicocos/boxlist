package handles

import (
	"context"
	"encoding/json"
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
