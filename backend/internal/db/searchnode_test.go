package db

import (
	"path/filepath"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestSearchIndexUsesLiteralPathsAndNames(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "search.db")))
	if err != nil {
		t.Fatal(err)
	}
	oldDB, oldConf := db, conf.Conf
	db = database
	conf.Conf = &conf.Config{Database: conf.Database{Type: "sqlite3"}}
	t.Cleanup(func() {
		conn, _ := database.DB()
		conn.Close()
		db, conf.Conf = oldDB, oldConf
	})
	if err := db.AutoMigrate(&model.SearchNode{}); err != nil {
		t.Fatal(err)
	}
	nodes := []model.SearchNode{
		{Parent: "/", Name: "Photos_100%!", IsDir: true},
		{Parent: "/Photos_100%!", Name: "albums", IsDir: true},
		{Parent: "/Photos_100%!/albums", Name: "pic_100%!.jpg"},
		{Parent: "/Photos_100%!/albums", Name: "pic-1000!.jpg"},
		{Parent: "/PhotosX1000!/albums", Name: "different.jpg"},
		{Parent: "/photos_100%!/albums", Name: "lowercase.jpg"},
		{Parent: "/Photos_100%!old/albums", Name: "sibling.jpg"},
	}
	if err := BatchCreateSearchNodes(&nodes); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		keywords string
		scope    int
		want     int64
	}{
		{"", 0, 3}, {"", 1, 1}, {"", 2, 2}, {"_100%!", 2, 1},
	} {
		req := model.SearchReq{Parent: "/Photos_100%!", Keywords: tc.keywords, Scope: tc.scope, PageReq: model.PageReq{Page: 1, PerPage: 10}}
		results, total, err := SearchNode(t.Context(), req, false)
		if err != nil || total != tc.want || int64(len(results)) != tc.want {
			t.Errorf("search %q scope %d got %d results, total %d, err %v; want %d", tc.keywords, tc.scope, len(results), total, err, tc.want)
		}
	}
	if err := DeleteSearchNodesByParent("/Photos_100%!"); err != nil {
		t.Fatal(err)
	}
	var remaining []model.SearchNode
	if err := db.Order("name").Find(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	want := []string{"different.jpg", "lowercase.jpg", "sibling.jpg"}
	if len(remaining) != len(want) {
		t.Fatalf("after removing one indexed folder, got %+v; want %v", remaining, want)
	}
	for i, node := range remaining {
		if node.Name != want[i] {
			t.Errorf("remaining node %d = %q, want %q", i, node.Name, want[i])
		}
	}
}
