package op

import (
	"slices"
	"sync"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

type sortedStorage struct {
	driver.Meta
	orderBy string
}

func (sortedStorage) Config() driver.Config { return driver.Config{LocalSort: true} }

func (s sortedStorage) GetStorage() *model.Storage {
	return &model.Storage{Sort: model.Sort{OrderBy: s.orderBy, OrderDirection: "asc"}}
}

func listingNames(objs []model.Obj) []string {
	names := make([]string, len(objs))
	for i, obj := range objs {
		names[i] = obj.GetName()
	}
	return names
}

func TestDirectoryCacheSnapshots(t *testing.T) {
	storage := sortedStorage{orderBy: "name"}
	initial := []model.Obj{
		&model.Object{Name: "c"},
		&model.Object{Name: "e"},
		&model.Object{Name: "f"},
	}
	cache := newDirectoryCache(initial)
	old := cache.GetSortedObjects(storage)
	cache.UpdateObject("c", &model.Object{Name: "z"})
	renamed := cache.GetSortedObjects(storage)
	cache.RemoveObject("f")
	removed := cache.GetSortedObjects(storage)
	cache.UpdateObject("", &model.Object{Name: "a"})
	cache.RemoveObject("z")
	latest := cache.GetSortedObjects(storage)

	for _, check := range []struct {
		name string
		got  []model.Obj
		want []string
	}{
		{"initial listing", initial, []string{"c", "e", "f"}},
		{"first cache hit", old, []string{"c", "e", "f"}},
		{"after rename", renamed, []string{"e", "f", "z"}},
		{"after removal", removed, []string{"e", "z"}},
		{"after batch", latest, []string{"a", "e"}},
	} {
		if got := listingNames(check.got); !slices.Equal(got, check.want) {
			t.Errorf("%s = %v, want %v", check.name, got, check.want)
		}
	}
}

func TestDirectoryCacheEqualSizes(t *testing.T) {
	storage := sortedStorage{orderBy: "size"}
	cache := newDirectoryCache([]model.Obj{
		&model.Object{Name: "first", Size: 1},
		&model.Object{Name: "second", Size: 1},
	})
	for range 2 {
		cache.UpdateObject("empty", &model.Object{Name: "empty"})
		names := listingNames(cache.GetSortedObjects(storage))
		if !slices.Equal(names, []string{"empty", "first", "second"}) {
			t.Fatalf("unstable order for equal sizes: %v", names)
		}
	}
}

func TestDirectoryCacheLookupsWhileEditing(t *testing.T) {
	storage := sortedStorage{orderBy: "name"}
	initial := []model.Obj{
		&model.Object{Name: "a"},
		&model.Object{Name: "b"},
		&model.Object{Name: "c"},
	}
	cache := newDirectoryCache(initial)
	for range 16 {
		if got := cache.getObject(storage, "b"); got != initial[1] {
			t.Fatalf("cached lookup: %v", got)
		}
	}
	cache.RemoveObject("a")
	cache.RemoveObject("a")
	cache.UpdateObject("b", &model.Object{Name: "z"})
	cache.UpdateObject("", &model.Object{Name: "a"})
	cache.UpdateObject("missing", &model.Object{Name: "b"})
	cache.RemoveObject("c")
	for _, name := range []string{"a", "b", "z"} {
		if got := cache.getObject(storage, name); got == nil || got.GetName() != name {
			t.Errorf("lookup %q after mutation: %v", name, got)
		}
	}
	if cache.getObject(storage, "c") != nil || cache.getObject(storage, "Z") != nil {
		t.Fatal("returned a removed or differently cased entry")
	}
	if got := listingNames(cache.GetSortedObjects(storage)); !slices.Equal(got, []string{"a", "b", "z"}) {
		t.Fatalf("published listing: %v", got)
	}
	if got := listingNames(initial); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("modified an older snapshot: %v", got)
	}
	if got := cache.getObject(storage, "z"); got == nil || got.GetName() != "z" {
		t.Fatalf("stale position after sorting: %v", got)
	}
}

func TestDirectoryCacheDuplicateNames(t *testing.T) {
	storage := sortedStorage{orderBy: "size"}
	first := &model.Object{Name: "same", Size: 5}
	cache := newDirectoryCache([]model.Obj{first})
	for range 16 {
		cache.getObject(storage, "same")
	}
	smaller := &model.Object{Name: "same", Size: 2}
	cache.UpdateObject("", smaller)
	if got := cache.getObject(storage, "same"); got != smaller {
		t.Fatalf("expected the first match in sorted order, got %v", got)
	}
	cache.RemoveObject("same")
	if got := cache.getObject(storage, "same"); got != first {
		t.Fatalf("lost the remaining entry: %v", got)
	}
}

func TestDirectoryCacheConcurrentReaders(t *testing.T) {
	storage := sortedStorage{orderBy: "name"}
	cache := newDirectoryCache([]model.Obj{&model.Object{Name: "file"}})
	var group sync.WaitGroup
	for i := range 5 {
		group.Go(func() {
			for n := range 300 {
				if i == 0 {
					cache.UpdateObject("file", &model.Object{Name: "file", Size: int64(n)})
				}
				if obj := cache.getObject(storage, "file"); obj == nil || obj.GetName() != "file" {
					t.Errorf("unexpected lookup %v", obj)
					return
				}
				got := cache.GetSortedObjects(storage)
				if len(got) != 1 || got[0].GetName() != "file" {
					t.Errorf("unexpected listing %v", got)
					return
				}
			}
		})
	}
	group.Wait()
}
