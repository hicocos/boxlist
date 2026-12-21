package handles

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/task_group"
	"github.com/OpenListTeam/OpenList/v4/server/middlewares"
	"github.com/OpenListTeam/OpenList/v4/server/webdav"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type operationCounts struct{ Completed, Skipped, Removed int }

func TestMoveCleanupRechecksDestination(t *testing.T) {
	user := &model.User{ID: 1, BasePath: "/batch", Permission: 0xff}
	root, _ := localHandlerTest(t, user, gin.New())
	from, to := filepath.Join(root, "source"), filepath.Join(root, "dst", "source")
	for _, file := range []string{from, to} {
		if err := os.WriteFile(file, []byte("only copy"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(t.Context(), conf.UserKey, user)
	source, err := fs.Get(ctx, "/batch/source", &fs.GetArgs{})
	if err != nil {
		t.Fatal(err)
	}
	move := &task_group.MoveSource{SrcMountPath: "/batch", DstMountPath: "/batch", SrcPath: "/source"}
	move.Record("/source", "/dst/source", source)
	// The destination changed after the copy finished, before group cleanup.
	if err := os.Remove(to); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(from, to); err != nil {
		t.Skip(err)
	}
	task_group.HookAndRemove(ctx, "/batch/dst", move)
	if data, err := os.ReadFile(from); err != nil || string(data) != "only copy" {
		t.Fatalf("lost source after destination changed: %q, %v", data, err)
	}
}

// Use the same mounted files and metadata as the JSON file operations.
func TestWebDAVTransfers(t *testing.T) {
	user := &model.User{ID: 1, BasePath: "/batch", Permission: 0x3ff}
	root, _ := localHandlerTest(t, user, gin.New())
	dav := &webdav.Handler{Prefix: "/dav", LockSystem: webdav.NewMemLS()}
	call := func(method, name, dst, overwrite, depth string, want int) {
		t.Helper()
		ctx := context.WithValue(t.Context(), conf.UserKey, user)
		req := httptest.NewRequestWithContext(ctx, method, "/dav/"+name, nil)
		if dst != "" {
			req.Header.Set("Destination", "/dav/"+dst)
		}
		if overwrite != "" {
			req.Header.Set("Overwrite", overwrite)
		}
		if depth != "" {
			req.Header.Set("Depth", depth)
		}
		rec := httptest.NewRecorder()
		dav.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s %s -> %s: got %d, want %d", method, name, dst, rec.Code, want)
		}
	}
	check := func(name, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != want {
			t.Errorf("%s: got %q (%v), want %q", name, data, err, want)
		}
	}
	for name, content := range map[string]string{"source": "hello", "dst/source": "leave me", "existing": "old"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call("COPY", "source", "duplicate", "F", "", 201)
	check("source", "hello")
	check("duplicate", "hello")
	call("COPY", "source", "dst/other", "F", "", 201)
	check("dst/other", "hello")
	check("dst/source", "leave me")
	call("COPY", "source", "existing", "F", "", 412)
	call("MOVE", "source", "existing", "F", "", 412)
	check("existing", "old")
	check("source", "hello")
	call("COPY", "source", "existing", "", "", 204)
	check("existing", "hello")
	call("MOVE", "source", "dst/renamed", "F", "", 201)
	check("dst/source", "leave me")
	check("dst/renamed", "hello")
	if _, err := os.Stat(filepath.Join(root, "source")); !os.IsNotExist(err) {
		t.Errorf("move left source behind: %v", err)
	}
	call("MOVE", "dst/renamed", "dst/other", "T", "", 204)
	call("COPY", "missing", "nowhere", "", "", 404)
	call("COPY", "existing", "missing/new", "", "", 409)
	call("COPY", "dst", "dst/inside", "", "", 403)
	call("COPY", "existing", "existing", "", "", 403)
	call("MOVE", "existing", "dst", "T", "", 409)
	call("COPY", "existing", "dst/other", "bad", "", 400)
	call("MOVE", "dst", "partial", "", "0", 400)
	call("COPY", "dst", "partial", "", "1", 400)
	call("COPY", "dst", "shallow", "", "0", 201)
	if children, err := os.ReadDir(filepath.Join(root, "shallow")); err != nil || len(children) != 0 {
		t.Errorf("depth zero: %v, %v", children, err)
	}
	call("COPY", "dst", "deep", "", "infinity", 201)
	check("deep/source", "leave me")
	if err := os.Symlink(filepath.Join(root, "dst"), filepath.Join(root, "link")); err == nil {
		call("COPY", "link", "followed", "", "", 201)
		check("followed/source", "leave me")
		call("COPY", "dst", "link/child", "", "", 403)
		call("MOVE", "dst/source", "link/source", "T", "", 403)
		check("dst/source", "leave me")
		if _, err := os.Stat(filepath.Join(root, "dst", "child")); !os.IsNotExist(err) {
			t.Errorf("copied directory into itself through a link: %v", err)
		}
	}

	rule := &model.Meta{Path: "/batch/existing", ReadUsers: []uint{2}, WriteUsers: []uint{2}}
	if err := op.CreateMeta(rule); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = op.DeleteMetaById(rule.ID) })
	call("COPY", "existing", "blocked", "", "", 403)
	call("MOVE", "duplicate", "existing", "T", "", 403)
	call("PUT", "existing", "", "", "", 403)
	call("DELETE", "existing", "", "", "", 403)
	check("existing", "hello")

	child := &model.Meta{Path: "/batch/deep/source", ReadUsers: []uint{2}}
	if err := op.CreateMeta(child); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = op.DeleteMetaById(child.ID) })
	call("COPY", "deep", "private", "", "", 403)
	call("MOVE", "deep", "private", "", "", 403)
	call("COPY", "deep", "empty", "", "0", 201)
	check("deep/source", "leave me")
}

func localHandlerTest(t *testing.T, user *model.User, r *gin.Engine) (string, func(*testing.T, string, string, int) operationCounts) {
	t.Helper()
	oldConf := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = oldConf })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dst"), 0755); err != nil {
		t.Fatal(err)
	}
	addition, err := json.Marshal(local.Addition{RootPath: driver.RootPath{RootFolderPath: root}, ShowHidden: true})
	if err != nil {
		t.Fatal(err)
	}
	id, err := op.CreateStorage(t.Context(), model.Storage{MountPath: "/batch", Driver: "Local", Addition: string(addition), Sort: model.Sort{OrderBy: "name", OrderDirection: "asc"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.DeleteStorageById(context.Background(), id); err != nil {
			t.Error(err)
		}
	})
	run := func(t *testing.T, route, body string, want int) operationCounts {
		t.Helper()
		ctx := context.WithValue(t.Context(), conf.UserKey, user)
		ctx = context.WithValue(ctx, conf.NoTaskKey, true)
		req := httptest.NewRequestWithContext(ctx, "POST", route, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var resp struct {
			Code int
			Data operationCounts
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Code != want {
			t.Errorf("%s %s: got %s, want code %d", route, body, rec.Body.String(), want)
		}
		return resp.Data
	}
	return root, run
}

func TestBatchOperations(t *testing.T) {
	user := &model.User{ID: 1, BasePath: "/batch", Permission: 0xff}
	r := gin.New()
	r.POST("/rename", FsRename)
	r.POST("/batch_rename", FsBatchRename)
	r.POST("/regex_rename", FsRegexRename)
	r.POST("/recursive_move", FsRecursiveMove)
	r.POST("/remove_empty_directory", FsRemoveEmptyDirectory)
	r.POST("/copy", FsCopy)
	r.POST("/move", FsMove)
	r.POST("/remove", FsRemove)
	r.POST("/decompress", FsArchiveDecompress)
	r.POST("/mkdir", FsMkdir)
	r.POST("/direct", FsGetDirectUploadInfo)
	r.POST("/upload", func(c *gin.Context) {
		c.Request.Header.Set("File-Path", "/dst/locked")
	}, middlewares.FsUp, FsStream)
	root, run := localHandlerTest(t, user, r)
	write := func(t *testing.T, name string) {
		t.Helper()
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, name, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != want {
			t.Errorf("%s: got %q (%v), want %q", name, data, err, want)
		}
	}
	absent := func(t *testing.T, name string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Errorf("%s still exists: %v", name, err)
		}
	}

	t.Run("reject the entire rename plan before the first change", func(t *testing.T) {
		for _, tc := range []struct {
			src, dst string
			code     int
		}{
			{"b.txt", "z.txt", 409}, // outside the first page
			{"b.txt", "Z.TXT", 409},
			{"b.txt", "a.txt", 409}, // a chain into another source
			{"b.txt", "NEW.txt", 409},
			{"a.txt", "other.txt", 409},
			{"missing", "other.txt", 409},
			{"b.txt", "../other", 403},
			{"b.txt", "", 403},
		} {
			for _, name := range []string{"a.txt", "b.txt", "z.txt"} {
				write(t, name)
			}
			run(t, "/batch_rename", `{"src_dir":"/","rename_objects":[{"src_name":"a.txt","new_name":"new.txt"},{"src_name":"`+tc.src+`","new_name":"`+tc.dst+`"}]}`, tc.code)
			for _, name := range []string{"a.txt", "b.txt", "z.txt"} {
				check(t, name, name)
			}
			absent(t, "new.txt")
		}
	})
	t.Run("allow unchanged and case-only names", func(t *testing.T) {
		write(t, "rename/one.txt")
		write(t, "rename/two.txt")
		run(t, "/batch_rename", `{"src_dir":"/rename","rename_objects":[{"src_name":"one.txt","new_name":"ONE.txt"},{"src_name":"two.txt","new_name":"two.txt"}]}`, 200)
		check(t, "rename/ONE.txt", "rename/one.txt")
		check(t, "rename/two.txt", "rename/two.txt")
	})
	t.Run("regex cannot collapse multiple files into one", func(t *testing.T) {
		write(t, "regex/a")
		write(t, "regex/b")
		run(t, "/regex_rename", `{"src_dir":"/regex","src_name_regex":"^[ab]$","new_name_regex":"one"}`, 409)
		check(t, "regex/a", "regex/a")
		check(t, "regex/b", "regex/b")
		run(t, "/regex_rename", `{"src_dir":"/regex","src_name_regex":"^([ab])$","new_name_regex":"file-$1"}`, 200)
		check(t, "regex/file-a", "regex/a")
		check(t, "regex/file-b", "regex/b")
	})
	t.Run("check all archive sources before extraction", func(t *testing.T) {
		old := user.Permission
		user.Permission |= 1 << 13
		t.Cleanup(func() { user.Permission = old })
		write(t, "archives/first.zip")
		write(t, "archives/second.zip")
		meta := &model.Meta{Path: "/batch/archives/second.zip", ReadUsers: []uint{2}}
		if err := op.CreateMeta(meta); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteMetaById(meta.ID); err != nil {
				t.Error(err)
			}
		})
		run(t, "/decompress", `{"src_dir":"/archives","dst_dir":"/dst","name":[]}`, 400)
		run(t, "/decompress", `{"src_dir":"/archives","dst_dir":"/dst","name":["first.zip","../other.zip"]}`, 403)
		run(t, "/decompress", `{"src_dir":"/archives","dst_dir":"/dst","name":["first.zip","missing.zip"]}`, 409)
		run(t, "/decompress", `{"src_dir":"/archives","dst_dir":"/dst","name":["first.zip","second.zip"]}`, 403)
	})
	t.Run("a writable parent does not override a restricted target", func(t *testing.T) {
		write(t, "dst/locked")
		for _, name := range []string{"locked", "new"} {
			meta := &model.Meta{Path: "/batch/dst/" + name, WriteUsers: []uint{2}}
			if err := op.CreateMeta(meta); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := op.DeleteMetaById(meta.ID); err != nil {
					t.Error(err)
				}
			})
		}
		run(t, "/mkdir", `{"path":"/dst/new"}`, 403)
		run(t, "/upload", "replace", 403)
		run(t, "/direct", `{"path":"/dst","file_name":"locked","file_size":7}`, 403)
		check(t, "dst/locked", "dst/locked")
		absent(t, "dst/new")
	})
	t.Run("aggregate move requires explicit overwrite", func(t *testing.T) {
		write(t, "src/sub/dup")
		write(t, "dst/dup")
		run(t, "/recursive_move", `{"src_dir":"/src","dst_dir":"/dst"}`, 403)
		run(t, "/recursive_move", `{"src_dir":"/src","dst_dir":"/dst","conflict_policy":"other"}`, 400)
		check(t, "dst/dup", "dst/dup")
		check(t, "src/sub/dup", "src/sub/dup")
		run(t, "/recursive_move", `{"src_dir":"/src","dst_dir":"/dst","conflict_policy":"overwrite"}`, 200)
		check(t, "dst/dup", "src/sub/dup")
		absent(t, "src/sub/dup")
	})
	t.Run("aggregate move resolves duplicates before moving any file", func(t *testing.T) {
		write(t, "flatten/other")
		write(t, "flatten/a/file")
		write(t, "flatten/b/file")
		for _, policy := range []string{"cancel", "overwrite"} {
			run(t, "/recursive_move", `{"src_dir":"/flatten","dst_dir":"/dst","conflict_policy":"`+policy+`"}`, 403)
			check(t, "flatten/other", "flatten/other")
			absent(t, "dst/file")
		}
		counts := run(t, "/recursive_move", `{"src_dir":"/flatten","dst_dir":"/dst","conflict_policy":"skip"}`, 200)
		if counts.Completed != 2 || counts.Skipped != 1 {
			t.Errorf("move result: %+v", counts)
		}
		check(t, "dst/other", "flatten/other")
		check(t, "dst/file", "flatten/a/file")
		check(t, "flatten/b/file", "flatten/b/file")
	})

	t.Run("remove empty descendants only and never traverse directory links", func(t *testing.T) {
		write(t, "tree/stays/file")
		write(t, "elsewhere/untouched")
		for _, name := range []string{"tree/empty/a/b", "tree/empty/another", "tree/stays/empty", "elsewhere/empty"} {
			if err := os.MkdirAll(filepath.Join(root, name), 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink("../elsewhere", filepath.Join(root, "tree", "link")); err != nil {
			t.Skip(err)
		}
		counts := run(t, "/remove_empty_directory", `{"src_dir":"/tree"}`, 200)
		if counts.Removed != 5 {
			t.Errorf("cleanup result: %+v", counts)
		}
		check(t, "tree/stays/file", "tree/stays/file")
		absent(t, "tree/empty")
		absent(t, "tree/stays/empty")
		if _, err := os.Stat(filepath.Join(root, "elsewhere", "empty")); err != nil {
			t.Error(err)
		}
		run(t, "/recursive_move", `{"src_dir":"/tree","dst_dir":"/dst","conflict_policy":"skip"}`, 200)
		check(t, "elsewhere/untouched", "elsewhere/untouched")
		absent(t, "dst/untouched")
		write(t, "elsewhere/child/keep")
		run(t, "/remove_empty_directory", `{"src_dir":"/tree/link"}`, 403)
		run(t, "/recursive_move", `{"src_dir":"/tree/link/child","dst_dir":"/dst"}`, 403)
		check(t, "elsewhere/child/keep", "elsewhere/child/keep")
		if _, err := os.Stat(filepath.Join(root, "elsewhere", "empty")); err != nil {
			t.Error(err)
		}
	})
	t.Run("nested read-only directory aborts before mutations", func(t *testing.T) {
		write(t, "mixed/first")
		write(t, "mixed/protected/second")
		if err := os.MkdirAll(filepath.Join(root, "mixed", "empty"), 0755); err != nil {
			t.Fatal(err)
		}
		m := &model.Meta{Path: "/batch/mixed/protected", WriteUsers: []uint{2}}
		if err := op.CreateMeta(m); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteMetaById(m.ID); err != nil {
				t.Error(err)
			}
		})
		run(t, "/recursive_move", `{"src_dir":"/mixed","dst_dir":"/dst","conflict_policy":"overwrite"}`, 403)
		run(t, "/remove_empty_directory", `{"src_dir":"/mixed"}`, 403)
		check(t, "mixed/first", "mixed/first")
		check(t, "mixed/protected/second", "mixed/protected/second")
		if _, err := os.Stat(filepath.Join(root, "mixed", "empty")); err != nil {
			t.Error(err)
		}
	})
	t.Run("copy and move validate a nested destination before touching siblings", func(t *testing.T) {
		for _, route := range []string{"/copy", "/move"} {
			write(t, "choices/file")
			write(t, "choices/folder/nested/inside")
			run(t, route, `{"src_dir":"/choices","dst_dir":"/choices/folder/nested","names":["file","folder"],"overwrite":true}`, 400)
			check(t, "choices/file", "choices/file")
			absent(t, "choices/folder/nested/file")
		}
	})
	t.Run("copy and move check all sources and target types before writing", func(t *testing.T) {
		for _, route := range []string{"copy", "move"} {
			write(t, route+"/first")
			write(t, route+"/second")
			write(t, route+"/dst/second/child")
			for _, name := range []string{"missing", "second"} {
				run(t, "/"+route, `{"src_dir":"/`+route+`","dst_dir":"/`+route+`/dst","names":["first","`+name+`"],"overwrite":true}`, 409)
				check(t, route+"/first", route+"/first")
				absent(t, route+"/dst/first")
				check(t, route+"/dst/second/child", route+"/dst/second/child")
			}
		}
	})
	t.Run("copy out of a read-only folder without changing the source", func(t *testing.T) {
		write(t, "readable/note")
		m := &model.Meta{Path: "/batch/readable", WriteUsers: []uint{2}, WriteUsersSub: true}
		if err := op.CreateMeta(m); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteMetaById(m.ID); err != nil {
				t.Error(err)
			}
		})
		body := `{"src_dir":"/readable","dst_dir":"/dst","names":["note"]}`
		run(t, "/move", body, 403)
		run(t, "/copy", body, 200)
		check(t, "dst/note", "readable/note")
		check(t, "readable/note", "readable/note")
	})
	t.Run("merge moves only missing files", func(t *testing.T) {
		write(t, "merge/album/exists")
		write(t, "merge/album/sub/new")
		write(t, "dst/album/exists")
		run(t, "/move", `{"src_dir":"/merge","dst_dir":"/dst","names":["album"],"skip_existing":true}`, 200)
		check(t, "merge/album/exists", "merge/album/exists")
		check(t, "dst/album/exists", "dst/album/exists")
		check(t, "dst/album/sub/new", "merge/album/sub/new")
		absent(t, "merge/album/sub")
	})
	t.Run("an explicit per-file restriction prevents the whole move", func(t *testing.T) {
		write(t, "restricted/first")
		write(t, "restricted/second")
		m := &model.Meta{Path: "/batch/restricted/second", WriteUsers: []uint{2}}
		if err := op.CreateMeta(m); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteMetaById(m.ID); err != nil {
				t.Error(err)
			}
		})
		run(t, "/move", `{"src_dir":"/restricted","dst_dir":"/dst","names":["first","second"]}`, 403)
		run(t, "/rename", `{"path":"/restricted/second","name":"new"}`, 403)
		run(t, "/batch_rename", `{"src_dir":"/restricted","rename_objects":[{"src_name":"first","new_name":"1"},{"src_name":"second","new_name":"2"}]}`, 403)
		run(t, "/remove", `{"dir":"/restricted","names":["first","second"]}`, 403)
		run(t, "/remove", `{"dir":"/restricted","names":["first","second"],"as_task":true}`, 403)
		run(t, "/remove", `{"dir":"/","names":["restricted"]}`, 403)
		run(t, "/remove", `{"dir":"/","names":["restricted"],"as_task":true}`, 403)
		run(t, "/rename", `{"path":"/restricted","name":"changed"}`, 403)
		run(t, "/batch_rename", `{"src_dir":"/","rename_objects":[{"src_name":"restricted","new_name":"changed"}]}`, 403)
		run(t, "/move", `{"src_dir":"/","dst_dir":"/dst","names":["restricted"]}`, 403)
		run(t, "/copy", `{"src_dir":"/","dst_dir":"/dst","names":["restricted"]}`, 200)
		check(t, "dst/restricted/second", "restricted/second")
		check(t, "restricted/first", "restricted/first")
		check(t, "restricted/second", "restricted/second")
	})
	t.Run("a target alias cannot replace the source or move earlier siblings", func(t *testing.T) {
		write(t, "originals/first")
		write(t, "originals/second")
		if err := os.Symlink(filepath.Join(root, "originals", "second"), filepath.Join(root, "dst", "second")); err != nil {
			t.Skip(err)
		}
		for _, route := range []string{"/copy", "/move"} {
			run(t, route, `{"src_dir":"/originals","dst_dir":"/dst","names":["first","second"],"overwrite":true}`, 403)
			check(t, "originals/first", "originals/first")
			check(t, "originals/second", "originals/second")
			absent(t, "dst/first")
		}
	})
	t.Run("a restricted child is checked before any directory is copied", func(t *testing.T) {
		write(t, "set/first/file")
		write(t, "set/album/raw/one.jpg")
		write(t, "set-target/original")
		rule := &model.Meta{Path: "/batch/set/ALBUM/raw/one.jpg", ReadUsers: []uint{2}}
		if err := op.CreateMeta(rule); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = op.DeleteMetaById(rule.ID) })
		for _, route := range []string{"/copy", "/move"} {
			run(t, route, `{"src_dir":"/set","dst_dir":"/set-target","names":["first","album"]}`, 403)
		}
		absent(t, "set-target/first")
		absent(t, "set-target/album")
		check(t, "set/album/raw/one.jpg", "set/album/raw/one.jpg")
		run(t, "/copy", `{"src_dir":"/set","dst_dir":"/set-target","names":["first"]}`, 200)
		check(t, "set-target/first/file", "set/first/file")
	})
	t.Run("aggregate move never replaces a directory with a file", func(t *testing.T) {
		write(t, "collapse/before")
		write(t, "collapse/dir")
		write(t, "target/dir/child")
		run(t, "/recursive_move", `{"src_dir":"/collapse","dst_dir":"/target","conflict_policy":"overwrite"}`, 409)
		check(t, "collapse/before", "collapse/before")
		check(t, "target/dir/child", "target/dir/child")
	})
}
