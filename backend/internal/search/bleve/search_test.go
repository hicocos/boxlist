package bleve

import (
	"path/filepath"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestScopedFilenameSearch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index")
	index, err := Init(&dir)
	if err != nil {
		t.Fatal(err)
	}
	b := &Bleve{BIndex: index}
	t.Cleanup(func() { _ = index.Close() })
	nodes := []model.SearchNode{
		{Parent: "/photos", Name: "Summer Report [1].txt"},
		{Parent: "/photos", Name: "Report for SUMMER", IsDir: true},
		{Parent: "/photos", Name: "旅行日记.txt"},
		{Parent: "/photos-2", Name: "summer report outside.txt"},
	}
	if err := b.BatchIndex(t.Context(), nodes); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		scope int
		want  int64
	}{
		{"Summer Report", 0, 2},
		{"REPORT SUMMER", 1, 1},
		{"Summer Report [1].txt", 2, 1},
		{"行日", 2, 1},
	} {
		req := model.SearchReq{Parent: "/photos", Keywords: tc.query, Scope: tc.scope, PageReq: model.PageReq{Page: 1, PerPage: 5}}
		files, total, err := b.Search(t.Context(), req)
		if err != nil || total != tc.want || int64(len(files)) != tc.want {
			t.Errorf("search %q scope %d got total=%d, %d files, err=%v; want %d", tc.query, tc.scope, total, len(files), err, tc.want)
		}
	}
}
