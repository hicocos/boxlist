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
