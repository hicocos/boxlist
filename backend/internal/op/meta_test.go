package op

import (
	"fmt"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNearestMeta(t *testing.T) {
	index := newMetaIndex([]model.Meta{
		{Path: "/"},
		{Path: "/Music"},
		{Path: "/Music/Live"},
		{Path: "/music/live"},
		{Path: "/文/Σ/K/ſ"},
	})
	for path, want := range map[string]string{
		"/":                 "/",
		"/music2":           "/",
		"/music/other":      "/Music",
		"Music\\Live/track": "/Music/Live",
		"/music/live/track": "/music/live",
		"/文/ς/K/s/track":    "/文/Σ/K/ſ",
	} {
		if got, err := index.nearest(path); err != nil || got.Path != want {
			t.Errorf("nearest(%q) = %v, %v, want %q", path, got, err, want)
		}
	}
	if _, err := index.nearest("/MUSIC/live/track"); err == nil || err == errs.MetaNotFound {
		t.Error("ambiguous casing should fail without falling back to the parent")
	}
}

func TestMetaIndexQueriesAndInvalidation(t *testing.T) {
	old := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() {
		conf.Conf = old
		metaSnapshot.Store(nil)
	})
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)

	queries := 0
	if err := database.Callback().Query().Before("gorm:query").Register("count_queries", func(*gorm.DB) {
		queries++
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		if _, err := GetNearestMeta(fmt.Sprintf("/a/%d", i)); err != errs.MetaNotFound {
			t.Fatalf("unexpected lookup result %v", err)
		}
	}
	if queries != 1 {
		t.Fatalf("expected one metadata query for all paths, got %d", queries)
	}
	if resolve, err := GetMetaResolver(); err != nil || resolve != nil {
		t.Fatalf("expected an empty search snapshot, got error %v", err)
	}

	rule := &model.Meta{Path: "a/", Password: "one", ReadUsers: []uint{7}}
	if err := CreateMeta(rule); err != nil {
		t.Fatal(err)
	}
	resolve, err := GetMetaResolver()
	if err != nil || resolve == nil {
		t.Fatalf("missing search snapshot: %v", err)
	}
	before, err := resolve("/A/child")
	if err != nil {
		t.Fatal(err)
	}
	_, children, err := GetChildReadRules("/")
	if err != nil || !children["A"] {
		t.Fatalf("read rule not indexed under its parent: %v, %v", children, err)
	}
	if below, err := GetRestrictedDescendants("/"); err != nil || len(below) != 1 || below[0].Path != "/a" {
		t.Fatalf("missing descendant restriction: %v, %v", below, err)
	}
	if below, err := GetRestrictedDescendants("/a"); err != nil || len(below) != 0 {
		t.Fatalf("directory counted as its own descendant: %v, %v", below, err)
	}
	rule.Path, rule.Password = "/b", "two"
	if err := UpdateMeta(rule); err != nil {
		t.Fatal(err)
	}
	if _, err := GetNearestMeta("/a"); err != errs.MetaNotFound {
		t.Errorf("old path still matched after update, err = %v", err)
	}
	if previous, err := resolve("/a/other"); err != nil || previous != before {
		t.Fatalf("in-progress search changed snapshots: %v, %v", previous, err)
	}
	after, err := GetNearestMeta("/B/child")
	if err != nil || after.Password != "two" || before.Password != "one" {
		t.Fatalf("updated snapshot = %v, previous = %v, err = %v", after, before, err)
	}
	_, updated, err := GetChildReadRules("/")
	if err != nil || updated["A"] || !updated["B"] || !children["A"] {
		t.Fatalf("updated read rules = %v, previous = %v, err = %v", updated, children, err)
	}
	if err := DeleteMetaById(rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := GetNearestMeta("/b"); err != errs.MetaNotFound {
		t.Errorf("deleted path still matched, err = %v", err)
	}
	if _, children, err := GetChildReadRules("/"); err != nil || len(children) != 0 {
		t.Errorf("deleted rule still indexed: %v, %v", children, err)
	}
	if below, err := GetRestrictedDescendants("/"); err != nil || len(below) != 0 {
		t.Errorf("deleted restriction still indexed: %v, %v", below, err)
	}
}
