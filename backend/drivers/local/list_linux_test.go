package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestLocalListMatchesPortableMetadata(t *testing.T) {
	root := t.TempDir()
	dir := &model.Object{Path: root, IsFolder: true}
	d := &Local{}
	for _, name := range []string{"目录", uploadDirPrefix + "active", uploadDirPrefix + "inactive"} {
		if err := os.Mkdir(filepath.Join(root, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	staging := filepath.Join(root, uploadDirPrefix+"active")
	activeUploadDirs.Store(staging, true)
	t.Cleanup(func() { activeUploadDirs.Delete(staging) })
	d.directoryMap.Set(filepath.Join(root, "目录"), &DirectoryNode{fileSum: 23, directorySum: 41})
	for _, name := range []string{".hidden", "a10", "a2", "笔记 1.txt"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Unix(1600000000, 123456789)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"folder-link": "目录", "file-link": "a2", "broken": "missing"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, show := range []bool{false, true} {
		d.ShowHidden = show
		got, err := d.List(t.Context(), dir, model.ListArgs{})
		if err != nil {
			t.Fatal(err)
		}
		want, err := d.listDirPortable(t.Context(), root, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) || len(got) != map[bool]int{false: 7, true: 9}[show] {
			t.Fatalf("show hidden %t: got %d entries, portable %d", show, len(got), len(want))
		}
		for i, file := range got {
			if file.GetPath() == staging || !reflect.DeepEqual(file, want[i]) {
				t.Fatalf("show hidden %t: got %+v, want %+v", show, file, want[i])
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.List(ctx, dir, model.ListArgs{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled listing: %v", err)
	}
}
