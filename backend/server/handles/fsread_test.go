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

func TestSearchChecksFileReadRule(t *testing.T) {
	node := model.SearchNode{Parent: "/docs", Name: "private.txt"}
	resolve := func(path string) (*model.Meta, error) {
		if path == "/docs/private.txt" {
			return &model.Meta{Path: path, ReadUsers: []uint{1}}, nil
		}
		return &model.Meta{Path: "/docs"}, nil
	}
	user := &model.User{ID: 2, BasePath: "/docs"}
	filter := searchAccessFilter(user, "", resolve)
	if filter(node) {
		t.Fatal("search returned a file restricted to another reader")
	}
	user.ID = 1
	if !filter(node) {
		t.Fatal("search hid the file from its authorized reader")
	}
	user.ID = 2
	node.Name = "public.txt"
	if !filter(node) {
		t.Fatal("a file rule hid a sibling")
	}
}

func TestSearchScopeAndHiddenFiles(t *testing.T) {
	user := &model.User{ID: 2, BasePath: "/docs"}
	filter := searchAccessFilter(user, "", nil)
	if filter(model.SearchNode{Parent: "/docs2"}) || !filter(model.SearchNode{Parent: "/docs/a"}) {
		t.Fatal("a restricted base path must be checked even without metadata")
	}
	user.BasePath = "/"
	if searchAccessFilter(user, "", nil) != nil {
		t.Fatal("unrestricted root should use native pagination")
	}
	rule := &model.Meta{Path: "/docs", Hide: "^private\n[.]bak$", HSub: true, Password: "open", PSub: true}
	resolve := func(string) (*model.Meta, error) { return rule, nil }
	filter = searchAccessFilter(user, "open", resolve)
	for _, name := range []string{"private-1", "visible", "test.bak", "private-2"} {
		node := model.SearchNode{Parent: "/docs/a", Name: name}
		if filter(node) != (name == "visible") || searchAccessFilter(user, "wrong", resolve)(node) {
			t.Errorf("unexpected access to %q", name)
		}
	}
}
