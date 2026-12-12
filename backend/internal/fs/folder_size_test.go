package fs

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestFolderSizeVisibility(t *testing.T) {
	metas := []model.Meta{
		{Path: "/media/private", Password: "pw"},
		{Path: "/media/photos/raw", ReadUsers: []uint{7}, ReadUsersSub: true},
		{Path: "/media/Σ", Hide: "secret", HSub: true},
		{Path: "/media/ς/nested", Password: "pw"},
		{Path: "/MEDIA/Σ", Readme: "Public notes"},
	}
	visible := folderSizeVisibility(&model.User{ID: 8}, metas)
	for folder, want := range map[string]bool{
		"/":                       false,
		"/Media":                  false,
		"/media/private":          false,
		"/media/private/child":    true,
		"/media/photos":           false,
		"/media/photos/raw/child": false,
		"/media/photos/edited":    true,
		"/media/σ/other":          false,
		"/media2":                 true,
	} {
		if got := visible(folder); got != want {
			t.Errorf("visibility for %q = %v, want %v", folder, got, want)
		}
	}
	permitted := folderSizeVisibility(&model.User{ID: 7, Permission: 3}, metas)
	if !permitted("/media") {
		t.Error("all descendants are accessible to the permitted user")
	}
}
