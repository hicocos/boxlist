package db

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestSearchFilteredPages(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "search.db")))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	oldDB, oldConf := db, conf.Conf
	db, conf.Conf = database, &conf.Config{Database: conf.Database{Type: "sqlite3"}}
	t.Cleanup(func() {
		conn.Close()
		db, conf.Conf = oldDB, oldConf
	})
	if err := db.AutoMigrate(&model.SearchNode{}); err != nil {
		t.Fatal(err)
	}
	var nodes, visible []model.SearchNode
	for i := range 2010 {
		node := model.SearchNode{Parent: "/a/b", Name: fmt.Sprintf("file_%04d", i), Size: int64(i)}
		nodes = append(nodes, node)
		if i%3 != 0 {
			visible = append(visible, node)
		}
	}
	nodes = append(nodes, model.SearchNode{Parent: "/ab", Name: "file_0"},
		model.SearchNode{Parent: "/a", Name: "fileX0"},
		model.SearchNode{Parent: "/a", Name: "file_0", IsDir: true})
	slices.Reverse(nodes)
	if err := BatchCreateSearchNodes(&nodes); err != nil {
		t.Fatal(err)
	}
	req := model.SearchReq{Parent: "/a", Keywords: "file_", Scope: 2, PageReq: model.PageReq{Page: 21, PerPage: 50}}
	// Each row is checked once, including rows after the requested page.
	for _, fullText := range []bool{false, true} {
		visited := 0
		page, total, err := SearchNodeFiltered(t.Context(), req, fullText, func(node model.SearchNode) bool {
			visited++
			return node.Size%3 != 0
		})
		if err != nil || visited != 2010 || total != int64(len(visible)) || !slices.Equal(page, visible[1000:1050]) {
			t.Fatalf("checked %d, total %d, page length %d, error %v", visited, total, len(page), err)
		}
		page, total, err = SearchNodeFiltered(t.Context(), req, fullText, nil)
		if err != nil || total != 2010 || len(page) != 50 || page[0].Size != 1000 {
			t.Fatalf("unrestricted search: total %d, page length %d, error %v", total, len(page), err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	page, total, err := SearchNodeFiltered(ctx, req, false, func(node model.SearchNode) bool {
		cancel()
		return true
	})
	if !errors.Is(err, context.Canceled) || len(page) != 0 || total != 0 {
		t.Fatalf("canceled search returned %d rows, total %d, error %v", len(page), total, err)
	}
	req.Page = model.MaxInt
	page, total, err = SearchNodeFiltered(t.Context(), req, false, nil)
	if err != nil || len(page) != 0 || total != 2010 {
		t.Fatalf("out-of-range page: %d rows, total %d, error %v", len(page), total, err)
	}
}
