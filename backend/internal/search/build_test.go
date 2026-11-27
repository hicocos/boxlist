package search

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/search/searcher"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Hold the last batch open until the test releases it or the admin stops the build.
type heldBatch struct {
	searcher.Searcher
	entered chan struct{}
	finish  chan error
}

func (s *heldBatch) BatchIndex(ctx context.Context, _ []model.SearchNode) error {
	close(s.entered)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-s.finish:
		return err
	}
}

func TestIndexJobs(t *testing.T) {
	oldConf := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = oldConf })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)
	if err := database.Create(&model.User{Username: "admin", Role: model.ADMIN}).Error; err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, name := range []string{"old/hidden", "older/visible", "skip.txt", "z.txt"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	addition, err := json.Marshal(local.Addition{RootPath: driver.RootPath{RootFolderPath: root}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := op.CreateStorage(t.Context(), model.Storage{MountPath: "/library", Driver: "Local", Addition: string(addition)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = op.DeleteStorageById(context.Background(), id) })
	if err := Init("database_non_full_text"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Init("none"); updateIgnorePaths("") })
	updateIgnorePaths("/library/old\r\n/library/skip.txt\n\n")
	start := func(paths []string, rebuild bool) {
		t.Helper()
		if err := StartIndex(paths, 10, rebuild); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() *model.IndexProgress {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for Running() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if Running() {
			t.Fatal("index job did not finish")
		}
		p, err := Progress()
		if err != nil || !p.IsDone || p.LastDoneTime == nil {
			t.Fatalf("unexpected progress %+v, err %v", p, err)
		}
		return p
	}

	op.Cache.SetUser("cached-user", &model.User{Username: "cached-user"})
	start([]string{"/"}, true)
	p := wait()
	if _, ok := op.Cache.GetUser("cached-user"); !ok {
		t.Fatal("reporting build progress flushed the user cache")
	}
	if p.Error != "" || p.ObjCount != 4 {
		t.Fatalf("unexpected rebuild progress %+v", p)
	}
	if err := os.WriteFile(filepath.Join(root, "older", "new"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	// A trailing newline from the admin form and overlapping roots must
	// preserve both unrelated entries and descendants indexed by each root.
	start([]string{"/library", "/library/older", "", "/library"}, false)
	if p := wait(); p.Error != "" || p.ObjCount != 5 {
		t.Fatalf("partial update progress %+v", p)
	}
	var paths []string
	if err := database.Model(&model.SearchNode{}).Order("name").Pluck("name", &paths).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []string{"library", "new", "older", "visible", "z.txt"}) {
		t.Fatalf("indexed names = %v", paths)
	}
	if err := StartIndex([]string{""}, 10, false); err == nil {
		t.Fatal("accepted a blank partial update")
	}
	start([]string{"/library/missing", "/library/older"}, false)
	if p := wait(); !strings.Contains(p.Error, "missing") || p.ObjCount != 5 {
		t.Fatalf("one unavailable path prevented the healthy folder from being indexed: %+v", p)
	}

	engine := instance
	for _, stop := range []bool{false, true} {
		held := &heldBatch{Searcher: engine, entered: make(chan struct{}), finish: make(chan error, 1)}
		engineMu.Lock()
		instance = held
		engineMu.Unlock()
		start([]string{"/"}, true)
		select {
		case <-held.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("last index batch was not reached")
		}
		if err := StartIndex([]string{"/"}, 10, true); !errors.Is(err, errs.BuildIndexIsRunning) {
			t.Fatalf("concurrent rebuild: %v", err)
		}
		if err := Clear(t.Context()); !errors.Is(err, errs.BuildIndexIsRunning) {
			t.Fatalf("concurrent clear: %v", err)
		}
		if err := Init("none"); !errors.Is(err, errs.BuildIndexIsRunning) {
			t.Fatalf("concurrent change of search engine: %v", err)
		}
		wantErr := "index write failed"
		if stop {
			if !StopIndex() {
				t.Fatal("running job did not accept stop")
			}
			wantErr = context.Canceled.Error()
		} else {
			held.finish <- errors.New(wantErr)
		}
		if p := wait(); p.Error != wantErr || p.ObjCount != 0 {
			t.Fatalf("failed batch progress %+v, want %q with zero committed items", p, wantErr)
		}
	}
}
