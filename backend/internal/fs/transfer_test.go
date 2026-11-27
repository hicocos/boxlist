package fs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/internal/task_group"
	"github.com/OpenListTeam/tache"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestStorageTransfers(t *testing.T) {
	ctx := t.Context()
	syncCtx := context.WithValue(ctx, conf.NoTaskKey, true)
	oldConf := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = oldConf })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)
	mount := func(name string) string {
		root := t.TempDir()
		addition, err := json.Marshal(local.Addition{RootPath: driver.RootPath{RootFolderPath: root}, ShowHidden: true, DirectorySize: true})
		if err != nil {
			t.Fatal(err)
		}
		id, err := op.CreateStorage(ctx, model.Storage{MountPath: name, Driver: "Local", Addition: string(addition)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteStorageById(context.Background(), id); err != nil {
				t.Error(err)
			}
		})
		return root
	}
	src, dst := mount("/src"), mount("/dst")

	t.Run("move empty directories", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(src, "tree", "a", "b"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Move(syncCtx, "/src/tree", "/dst"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dst, "tree", "a", "b")); err != nil {
			t.Errorf("destination empty directory: %v", err)
		}
		if _, err := os.Stat(filepath.Join(src, "tree")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("source directory still present: %v", err)
		}
	})

	t.Run("mount root cannot be moved", func(t *testing.T) {
		writeFile(t, src, "root-child", "original")
		if _, err := fs.Move(syncCtx, "/src", "/dst"); err == nil {
			t.Fatalf("mount root move succeeded")
		}
		assertFile(t, src, "root-child", "original")
	})

	t.Run("cleanup verifies what the move transferred", func(t *testing.T) {
		writeFile(t, src, "edits/copied", "unchanged")
		writeFile(t, src, "edits/changed", "before")
		writeFile(t, dst, "edits/late", "same size")
		previous := task_group.TransferCoordinator
		task_group.TransferCoordinator = task_group.NewTaskGroupCoordinator("defer cleanup", func(ctx context.Context, group string, payloads ...any) {
			writeFile(t, src, "edits/late", "new bytes")
			writeFile(t, src, "edits/changed", "edited")
			modified := time.Unix(1800000000, 0)
			if err := os.Chtimes(filepath.Join(src, "edits", "changed"), modified, modified); err != nil {
				t.Fatal(err)
			}
			task_group.HookAndRemove(ctx, group, payloads...)
		})
		t.Cleanup(func() { task_group.TransferCoordinator = previous })
		if _, err := fs.Move(syncCtx, "/src/edits", "/dst"); err != nil {
			t.Fatal(err)
		}
		assertFile(t, src, "edits/late", "new bytes")
		assertFile(t, src, "edits/changed", "edited")
		assertFile(t, dst, "edits/late", "same size")
		assertFile(t, dst, "edits/changed", "before")
		assertFile(t, dst, "edits/copied", "unchanged")
		if _, err := os.Stat(filepath.Join(src, "edits/copied")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("transferred file still present: %v", err)
		}
	})

	t.Run("restored task retains concrete mounts", func(t *testing.T) {
		writeFile(t, src, "restored", "after restart")
		// An older persisted task has neither an in-memory group nor driver
		// pointers, and can already have a nonzero retry limit.
		var task fs.FileTransferTask
		if err := json.Unmarshal([]byte(`{"TaskType":1,"src_path":"/restored","dst_path":"/","src_storage_mp":"/src","dst_storage_mp":"/dst","max_retry":2}`), &task); err != nil {
			t.Fatal(err)
		}
		task.SetCtx(ctx)
		if err := task.Run(); err != nil {
			t.Fatal(err)
		}
		task.OnSucceeded()
		assertFile(t, dst, "restored", "after restart")
		if _, err := os.Stat(filepath.Join(src, "restored")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("restored move did not remove its source: %v", err)
		}
	})

	t.Run("cancel queued move releases destination group", func(t *testing.T) {
		previousManager, previousGroup := fs.MoveTaskManager, task_group.TransferCoordinator
		fs.MoveTaskManager = tache.NewManager[*fs.FileTransferTask](tache.WithWorks(1), tache.WithRunning(false))
		completed := make(chan struct{}, 2)
		task_group.TransferCoordinator = task_group.NewTaskGroupCoordinator("queued cancellation", func(ctx context.Context, group string, payloads ...any) {
			task_group.HookAndRemove(ctx, group, payloads...)
			completed <- struct{}{}
		})
		t.Cleanup(func() { fs.MoveTaskManager, task_group.TransferCoordinator = previousManager, previousGroup })
		writeFile(t, src, "cancelled", "keep")
		writeFile(t, src, "another", "move")
		cancelled, err := fs.Move(ctx, "/src/cancelled", "/dst")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Move(ctx, "/src/another", "/dst"); err != nil {
			t.Fatal(err)
		}
		fs.MoveTaskManager.Cancel(cancelled.GetID())
		fs.MoveTaskManager.Start()
		select {
		case <-completed:
		case <-time.After(2 * time.Second):
			t.Fatal("queued cancellation blocked the successful move")
		}
		assertFile(t, src, "cancelled", "keep")
		assertFile(t, dst, "another", "move")
		if _, err := os.Stat(filepath.Join(src, "another")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("successful move still has a source: %v", err)
		}
		conf.Conf.Tasks.AllowRetryCanceled = true
		t.Cleanup(func() { conf.Conf.Tasks.AllowRetryCanceled = false })
		fs.MoveTaskManager.Retry(cancelled.GetID())
		select {
		case <-completed:
		case <-time.After(2 * time.Second):
			t.Fatal("manual retry did not finish cleanup")
		}
		assertFile(t, dst, "cancelled", "keep")
		if _, err := os.Stat(filepath.Join(src, "cancelled")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("retried move still has a source: %v", err)
		}
	})

	for _, name := range []string{"direct", "queued"} {
		t.Run("partial move "+name, func(t *testing.T) {
			writeFile(t, src, name+"/a-good", "moved content")
			writeFile(t, src, name+"/z-conflict/child", "only original")
			writeFile(t, dst, name+"/z-conflict", "original destination")
			if name == "direct" {
				if _, err := fs.Move(syncCtx, "/src/"+name, "/dst"); err == nil {
					t.Fatal("move reported success for a conflicting directory")
				}
			} else {
				oldManager, oldCoordinator := fs.MoveTaskManager, task_group.TransferCoordinator
				fs.MoveTaskManager = tache.NewManager[*fs.FileTransferTask](tache.WithWorks(1), tache.WithRunning(false))
				done := make(chan struct{})
				task_group.TransferCoordinator = task_group.NewTaskGroupCoordinator("test moves", func(ctx context.Context, group string, payloads ...any) {
					task_group.HookAndRemove(ctx, group, payloads...)
					close(done)
				})
				t.Cleanup(func() { fs.MoveTaskManager, task_group.TransferCoordinator = oldManager, oldCoordinator })
				writeFile(t, src, "independent", "second move")
				for _, path := range []string{"/src/" + name, "/src/independent"} {
					if _, err := fs.Move(ctx, path, "/dst"); err != nil {
						t.Fatal(err)
					}
				}
				fs.MoveTaskManager.Start()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("transfer group did not complete")
				}
				assertFile(t, dst, "independent", "second move")
				if _, err := os.Stat(filepath.Join(src, "independent")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("independent successful move kept its source: %v", err)
				}
			}
			assertFile(t, src, name+"/a-good", "moved content")
			assertFile(t, src, name+"/z-conflict/child", "only original")
			assertFile(t, dst, name+"/z-conflict", "original destination")
		})
	}

	t.Run("merge copies only new children", func(t *testing.T) {
		for _, fixture := range []struct{ path, data string }{
			{"album/art/file", "new file"},
			{"album/cover", "source cover"},
			{"album/blocked/nested", "source directory"},
			{"album/notes", "source file"},
			{"target/album/cover", "destination cover"},
			{"target/album/blocked", "keep file"},
			{"target/album/notes/existing", "keep directory"},
		} {
			writeFile(t, src, fixture.path, fixture.data)
		}
		if _, err := fs.Merge(syncCtx, "/src/album", "/src/target"); err != nil {
			t.Fatal(err)
		}
		assertFile(t, src, "target/album/art/file", "new file")
		assertFile(t, src, "target/album/cover", "destination cover")
		assertFile(t, src, "target/album/blocked", "keep file")
		assertFile(t, src, "target/album/notes/existing", "keep directory")
		if _, err := fs.Merge(syncCtx, "/src/album", "/src/album/art"); err == nil {
			t.Fatal("merged a directory inside itself")
		}
	})

	t.Run("upload over directory", func(t *testing.T) {
		// Calculated directory sizes can be zero even when a folder has children.
		writeFile(t, dst, "directory/empty-file", "")
		if _, err := fs.List(ctx, "/dst", &fs.ListArgs{Refresh: true}); err != nil {
			t.Fatal(err)
		}
		file := &stream.FileStream{Obj: &model.Object{Name: "directory", Size: 1}, Reader: strings.NewReader("x")}
		if err := fs.PutDirectly(ctx, "/dst", file); err == nil {
			t.Errorf("upload replaced a directory")
		}
		assertFile(t, dst, "directory/empty-file", "")
	})

	t.Run("unknown length upload read failure", func(t *testing.T) {
		writeFile(t, dst, "original", "existing content")
		readErr := errors.New("source unavailable")
		r, w := io.Pipe()
		if err := w.CloseWithError(readErr); err != nil {
			t.Fatal(err)
		}
		file := &stream.FileStream{Obj: &model.Object{Name: "original", Size: -1}, Reader: r}
		if err := fs.PutDirectly(ctx, "/dst", file); !errors.Is(err, readErr) {
			t.Errorf("upload returned %v, want input error", err)
		}
		assertFile(t, dst, "original", "existing content")
	})

	t.Run("empty unknown length streams report zero", func(t *testing.T) {
		for _, reader := range []io.Reader{io.NopCloser(strings.NewReader("")), bytes.NewReader(nil)} {
			file := &stream.FileStream{Obj: &model.Object{Name: "empty-upload", Size: -1}, Reader: reader}
			if err := fs.PutDirectly(ctx, "/dst", file); err != nil {
				t.Fatal(err)
			}
			if file.GetSize() != 0 {
				t.Errorf("empty upload size is %d", file.GetSize())
			}
		}
	})

	t.Run("cancelled remote overwrite restores original", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "note", "")
		writeFile(t, root, "note.openlist_to_delete", "other user file")
		uploadCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &noOverwriteLocal{
			Local:  &local.Local{Addition: local.Addition{RootPath: driver.RootPath{RootFolderPath: root}}},
			cancel: cancel,
		}
		store.MountPath = "/remote-overwrite"
		file := &stream.FileStream{Obj: &model.Object{Name: "note", Size: 1}, Reader: strings.NewReader("x")}
		if err := op.Put(uploadCtx, store, "/", file, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("upload returned %v", err)
		}
		assertFile(t, root, "note", "")
		assertFile(t, root, "note.openlist_to_delete", "other user file")
		names, err := os.ReadDir(root)
		if err != nil || len(names) != 2 {
			t.Errorf("overwrite cleanup left entries: %v, %v", names, err)
		}
	})

	t.Run("moving directory symlink keeps its target", func(t *testing.T) {
		target := t.TempDir()
		writeFile(t, target, "nested/value", "linked data")
		if err := os.Symlink(target, filepath.Join(src, "linked-folder")); err != nil {
			t.Skip(err)
		}
		if _, err := fs.Move(syncCtx, "/src/linked-folder", "/dst"); err != nil {
			t.Fatal(err)
		}
		assertFile(t, target, "nested/value", "linked data")
		assertFile(t, dst, "linked-folder/nested/value", "linked data")
		if _, err := os.Lstat(filepath.Join(src, "linked-folder")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("moved symlink remains: %v", err)
		}
	})

	t.Run("local upload commits complete data", func(t *testing.T) {
		writeFile(t, dst, "upload", "old data")
		for _, name := range []string{"upload", "new-upload"} {
			file := &stream.FileStream{Obj: &model.Object{Name: name, Size: 12}, Reader: strings.NewReader("partial")}
			if err := fs.PutDirectly(ctx, "/dst", file); err == nil {
				t.Errorf("short upload to %s succeeded", name)
			}
		}
		assertFile(t, dst, "upload", "old data")
		if _, err := os.Stat(filepath.Join(dst, "new-upload")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("incomplete new file present: %v", err)
		}

		r, w := io.Pipe()
		result := make(chan error, 1)
		go func() {
			file := &stream.FileStream{Obj: &model.Object{Name: "upload", Size: 7}, Reader: r}
			result <- fs.PutDirectly(ctx, "/dst", file)
		}()
		if _, err := io.WriteString(w, "par"); err != nil {
			t.Fatal(err)
		}
		assertFile(t, dst, "upload", "old data")
		if err := w.CloseWithError(io.ErrUnexpectedEOF); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("broken upload returned %v", err)
		}
		assertFile(t, dst, "upload", "old data")
		modified := time.Unix(1700000000, 0)
		file := &stream.FileStream{Obj: &model.Object{Name: "upload", Size: 3, Modified: modified}, Reader: strings.NewReader("new")}
		if err := fs.PutDirectly(ctx, "/dst", file); err != nil {
			t.Fatal(err)
		}
		assertFile(t, dst, "upload", "new")
		info, err := os.Stat(filepath.Join(dst, "upload"))
		if err != nil || !info.ModTime().Equal(modified) {
			t.Errorf("upload modification time: %v, %v", info, err)
		}
	})

	t.Run("upload preserves links and file mode", func(t *testing.T) {
		writeFile(t, dst, "linked", "before")
		target := filepath.Join(dst, "linked")
		if err := os.Chmod(target, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(target, filepath.Join(dst, "hard")); err != nil {
			t.Skip(err)
		}
		if err := os.Symlink("linked", filepath.Join(dst, "sym")); err != nil {
			t.Skip(err)
		}
		for _, name := range []string{"hard", "sym"} {
			file := &stream.FileStream{Obj: &model.Object{Name: name, Size: 3, Modified: time.Now()}, Reader: strings.NewReader(name[:3])}
			if err := fs.PutDirectly(ctx, "/dst", file); err != nil {
				t.Fatal(err)
			}
			assertFile(t, dst, "linked", name[:3])
			assertFile(t, dst, "hard", name[:3])
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
				t.Errorf("existing permissions changed: %v, %v", info, err)
			}
		}
	})

	t.Run("concurrent uploads update directory sizes", func(t *testing.T) {
		if err := fs.MakeDir(ctx, "/dst/parallel"); err != nil {
			t.Fatal(err)
		}
		storage, err := op.GetStorageByMountPath("/dst")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := op.List(ctx, storage, "/", model.ListArgs{Refresh: true}); err != nil {
			t.Fatal(err)
		}
		const workers = 5
		start := make(chan struct{})
		result := make(chan error, workers)
		for i := range workers {
			go func() {
				<-start
				name := string(rune('a' + i))
				file := &stream.FileStream{Obj: &model.Object{Name: name, Size: 3, Modified: time.Now()}, Reader: strings.NewReader("abc")}
				result <- fs.PutDirectly(ctx, "/dst/parallel", file)
			}()
		}
		close(start)
		for range workers {
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		}
		obj, err := op.Get(ctx, storage, "/parallel")
		if err != nil || obj.GetSize() != workers*3 {
			t.Errorf("directory size after uploads: %v, %v", obj, err)
		}
	})
}

type noOverwriteLocal struct {
	*local.Local
	cancel context.CancelFunc
}

func (s *noOverwriteLocal) Config() driver.Config {
	cfg := s.Local.Config()
	cfg.NoOverwriteUpload = true
	return cfg
}

func (s *noOverwriteLocal) Put(ctx context.Context, dir model.Obj, file model.FileStreamer, up driver.UpdateProgress) error {
	s.cancel()
	return ctx.Err()
}

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	filename := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, root, name, want string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(content) != want {
		t.Errorf("%s: got %q, %v; want %q", name, content, err, want)
	}
}
