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

func TestLookupTrackedSources(t *testing.T) {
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
	if err := db.AutoMigrate(&model.Storage{}, &DerivativeSource{}, &Artifact{}); err != nil {
		t.Fatal(err)
	}
	m := &Manager{db: db, root: root, ctx: t.Context(), cfg: Config{Enabled: true}}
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
