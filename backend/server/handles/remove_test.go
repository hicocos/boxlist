package handles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/tache"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRemoveTaskAPI(t *testing.T) {
	oldConf, oldManager := conf.Conf, fs.RemoveTaskManager
	conf.Conf = conf.DefaultConfig(t.TempDir())
	manager := tache.NewManager[*fs.RemoveTask](tache.WithWorks(1), tache.WithRunning(false))
	fs.RemoveTaskManager = manager
	t.Cleanup(func() { conf.Conf, fs.RemoveTaskManager = oldConf, oldManager })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)

	root := t.TempDir()
	addition, _ := json.Marshal(local.Addition{RootPath: driver.RootPath{RootFolderPath: root}, ShowHidden: true})
	id, err := op.CreateStorage(t.Context(), model.Storage{MountPath: "/test", Driver: "Local", Addition: string(addition)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.DeleteStorageById(context.Background(), id); err != nil {
			t.Error(err)
		}
	})
	owner := &model.User{Username: "owner", BasePath: "/test", Permission: 1 << 7, Password: "must-not-persist"}
	if err := op.CreateUser(owner); err != nil {
		t.Fatal(err)
	}
	other := &model.User{ID: owner.ID + 1, Username: "other", BasePath: "/test"}
	for _, name := range []string{"a", "b", "keep", "later", "sync"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := gin.New()
	r.POST("/fs/remove", FsRemove)
	SetupTaskRoute(r.Group("/task"))
	call := func(user *model.User, url, body string, want int) json.RawMessage {
		t.Helper()
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), conf.UserKey, user))
		defer cancel() // closing the tab after receiving the response must not cancel the task
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequestWithContext(ctx, method, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var resp struct {
			Code int
			Data json.RawMessage
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Code != want {
			t.Fatalf("%s returned %d %s", url, w.Code, w.Body.String())
		}
		return resp.Data
	}
	submit := func(name string) TaskInfo {
		t.Helper()
		data := call(owner, "/fs/remove", `{"as_task":true,"dir":"/","names":[`+name+`]}`, 200)
		var info TaskInfo
		if err := json.Unmarshal(data, &info); err != nil || info.ID == "" || info.State != tache.StatePending {
			t.Fatalf("expected queued task: %s", data)
		}
		return info
	}
	call(other, "/fs/remove", `{"as_task":true,"dir":"/","names":["keep"]}`, 403)
	call(owner, "/fs/remove", `{"as_task":true,"dir":"/","names":["keep","../a"]}`, 403)
	call(owner, "/fs/remove", `{"as_task":true,"dir":"/","names":[]}`, 400)
	call(&model.User{Role: model.ADMIN, Permission: 1 << 7, BasePath: "/"}, "/fs/remove", `{"as_task":true,"dir":"/","names":["test"]}`, 403)
	if len(manager.GetAll()) != 0 {
		t.Fatal("invalid selection was enqueued")
	}
	call(owner, "/fs/remove", `{"dir":"/","names":["sync"]}`, 200)
	if _, err := os.Stat(filepath.Join(root, "sync")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy remove did not complete synchronously: %v", err)
	}

	job := submit(`"a","b","a"`)
	if job.Removal.Selected != 2 || job.Removal.Dir != "/" {
		t.Fatalf("unexpected selection %+v", job)
	}
	call(other, "/task/remove/cancel?tid="+job.ID, "{}", 404)
	call(other, "/task/remove/info?tid="+job.ID, "{}", 404)
	call(owner, "/task/remove/delete?tid="+job.ID, "{}", 409)
	canceled := submit(`"keep"`)
	call(owner, "/task/remove/cancel?tid="+canceled.ID, "{}", 200)
	checkpoint, err := json.Marshal(manager.GetAll())
	if err != nil || bytes.Contains(checkpoint, []byte("must-not-persist")) {
		t.Fatal("unsafe history")
	}
	var restored []*fs.RemoveTask
	if err := json.Unmarshal(checkpoint, &restored); err != nil {
		t.Fatal(err)
	}
	for _, task := range restored {
		if task.GetState() != tache.StateFailed && task.GetState() != tache.StateCanceled {
			t.Fatal("interrupted selection could replay")
		}
	}

	wait := func(id string, state tache.State) TaskInfo {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		var info TaskInfo
		for time.Now().Before(deadline) {
			data := call(owner, "/task/remove/info?tid="+id, "{}", 200)
			if err := json.Unmarshal(data, &info); err != nil {
				t.Fatal(err)
			}
			if info.State == state {
				return info
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("waiting for state %d, got %+v", state, info)
		return info
	}
	manager.Start()
	done := wait(job.ID, tache.StateSucceeded)
	if done.Progress != 100 || done.Removal.Deleted != 2 || done.Removal.Total != 2 || done.Removal.Failed != 0 {
		t.Fatalf("wrong result %+v", done)
	}
	wait(canceled.ID, tache.StateCanceled)
	manager.Pause()
	queued := submit(`"later"`)
	if err := op.CreateMeta(&model.Meta{Path: "/test", WriteUsers: []uint{other.ID}}); err != nil {
		t.Fatal(err)
	}
	manager.Start()
	wait(queued.ID, tache.StateFailed)
	for _, name := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists", name)
		}
	}
	for _, name := range []string{"keep", "later"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%s removed unexpectedly", name)
		}
	}
	call(owner, "/task/remove/delete?tid="+job.ID, "{}", 200)
	call(owner, "/task/remove/info?tid="+job.ID, "{}", 404)
}
