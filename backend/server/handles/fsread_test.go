package handles

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestPaginationBounds(t *testing.T) {
	objs := []model.Obj{
		&model.Object{Name: "first"},
		&model.Object{Name: "second"},
		&model.Object{Name: "third"},
	}
	for _, tt := range []struct {
		page, size, count int
		first             string
	}{
		{0, 0, 3, "first"},
		{2, 2, 1, "third"},
		{4, 1, 0, ""},
		{3, 0, 0, ""},
		{model.MaxInt, model.MaxInt, 0, ""},
		{model.MaxInt, 5000, 0, ""},
	} {
		req := model.PageReq{Page: tt.page, PerPage: tt.size}
		req.Validate()
		total, page := pagination(objs, &req)
		if total != len(objs) || len(page) != tt.count || len(page) > 0 && page[0].GetName() != tt.first {
			t.Errorf("pagination(%+v) returned total %d, page %v", tt, total, page)
		}
	}
}
