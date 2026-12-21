package derivatives

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func testIndexManager(t *testing.T) *Manager {
	t.Helper()
	root := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "lookup.db")))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.Storage{}, &DerivativeSource{}, &Artifact{}, &Rule{}); err != nil {
		t.Fatal(err)
	}
	return &Manager{db: db, root: root, ctx: t.Context(), cfg: Config{Enabled: true}, events: make(chan string, 128), wake: make(chan struct{}, 1)}
}

func TestLookupTrackedSources(t *testing.T) {
	m := testIndexManager(t)
	db, root := m.db, m.root
	storage := model.Storage{ID: 1, MountPath: "/photos", Driver: "Local"}
	if err := db.Create(&storage).Error; err != nil {
		t.Fatal(err)
	}
	queries := 0
	if err := db.Callback().Query().Before("gorm:query").Register("count_queries", func(*gorm.DB) {
		queries++
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	objs := make([]model.Obj, lookupBatchSize+1)
	for i := range objs {
		objs[i] = model.StampObjObservation(&model.Object{Name: fmt.Sprintf("%d.jpg", i), Size: 128}, now)
	}
	found, err := m.Lookup(t.Context(), storage.MountPath, objs)
	if err != nil || len(found) != 0 || queries != 2 {
		t.Fatalf("untracked images: got %d results, %d queries, err %v", len(found), queries, err)
	}

	// Only the last image, in the second batch, has an existing thumbnail.
	last := len(objs) - 1
	name := objs[last].GetName()
	src := sourceFromObject(&storage, "/photos/"+name, objs[last])
	if err := db.Create(&src).Error; err != nil {
		t.Fatal(err)
	}
	id := digest(src.Key, "thumb")
	file := "artifacts/" + id[:2] + "/" + id + ".webp"
	full := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	art := Artifact{
		ID: id, SourceKey: src.Key, PathKey: src.PathKey, StorageID: storage.ID,
		Binding: src.Binding, Path: src.Path, Revision: src.Revision,
		Profile: "thumb", Version: ProfileVersion, File: file, Bytes: 4, State: "ready",
	}
	if err := db.Create(&art).Error; err != nil {
		t.Fatal(err)
	}
	// A late response from an earlier listing cannot invalidate newer work.
	for _, age := range []time.Duration{-time.Minute, time.Minute} {
		objs[last] = model.StampObjObservation(&model.Object{Name: name, Size: 256}, now.Add(age))
		found, err = m.Lookup(t.Context(), storage.MountPath, objs)
		if err != nil || (found[name]["thumb"].ID == id) != (age < 0) {
			t.Fatalf("lookup after %v: got %v, err %v", age, found, err)
		}
	}
	var updated Artifact
	if err := db.First(&updated, "id = ?", id).Error; err != nil || updated.State != "stale" {
		t.Fatalf("changed image: state %q, err %v", updated.State, err)
	}
}

func TestMutationBatches(t *testing.T) {
	m := testIndexManager(t)
	entries := []struct {
		path    string
		storage uint
		revoke  bool
	}{
		{"/old/a%_!", 1, true},
		{"/old/a%_!/cover", 1, true},
		{"/old/a123!/cover", 1, false},
		{"/old/a%_!other", 1, false},
		{"/new/photo", 1, true},
		{"/new/photo", 2, false},
		{"/new/last", 1, true},
	}
	for i, entry := range entries {
		key := fmt.Sprint(i)
		for _, record := range []any{
			&DerivativeSource{Key: key, StorageID: entry.storage, Path: entry.path},
			&Artifact{ID: key, StorageID: entry.storage, Path: entry.path, State: "ready"},
		} {
			if err := m.db.Create(record).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	updates := 0
	if err := m.db.Callback().Update().Before("gorm:update").Register("count_updates", func(*gorm.DB) {
		updates++
	}); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/old/a%_!", "/new/photo", "/../invalid"}
	for i := range 70 {
		paths = append(paths, fmt.Sprintf("/new/%d", i))
	}
	paths = append(paths, "/new/last")
	if err := m.Mutated(t.Context(), 1, paths...); err != ErrInvalidPath {
		t.Fatalf("invalid path error: %v", err)
	}
	if updates != 4 {
		t.Fatalf("got %d updates for two batches", updates)
	}
	for i, entry := range entries {
		var source DerivativeSource
		var art Artifact
		if err := m.db.First(&source, "source_key = ?", fmt.Sprint(i)).Error; err != nil {
			t.Fatal(err)
		}
		if err := m.db.First(&art, "id = ?", fmt.Sprint(i)).Error; err != nil {
			t.Fatal(err)
		}
		if source.Deleted != entry.revoke || (art.State == "stale") != entry.revoke {
			t.Errorf("%+v: deleted %t, state %s", entry, source.Deleted, art.State)
		}
	}
}

func TestDirectoryNotifications(t *testing.T) {
	m := testIndexManager(t)
	now := time.Now().UTC().Truncate(time.Second)
	later := now.Add(time.Hour)
	for _, root := range []string{"/a", "/b", "/c", "/d"} {
		rule := Rule{Path: root, Enabled: true, Recursive: root != "/b", Excludes: "excluded", LastRun: now, NextRun: later}
		if err := m.db.Create(&rule).Error; err != nil {
			t.Fatal(err)
		}
	}
	queries := 0
	if err := m.db.Callback().Query().Before("gorm:query").Register("count_events", func(*gorm.DB) {
		queries++
	}); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		m.Notify("/a/sub")
		m.Notify("/b/sub")
		m.Notify("/c/excluded")
		m.Notify("/d")
	}
	m.eventAt(<-m.events, now)
	if queries != 1 || len(m.events) != 0 || len(m.wake) != 0 {
		t.Fatalf("queries %d, pending %d, wakeups %d", queries, len(m.events), len(m.wake))
	}
	var rules []Rule
	if err := m.db.Find(&rules).Error; err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		want := later
		if r.Path == "/a" || r.Path == "/d" {
			want = now.Add(time.Minute)
		}
		if !r.NextRun.Equal(want) {
			t.Errorf("rule %q due at %v, want %v", r.Path, r.NextRun, want)
		}
	}
}
