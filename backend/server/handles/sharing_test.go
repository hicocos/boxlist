package handles

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/sharing"
	"github.com/gin-gonic/gin"
)

func TestSharingURLs(t *testing.T) {
	const base = "https://example.test/box"
	c, engine := gin.CreateTestContext(httptest.NewRecorder())
	engine.ContextWithFallback = true
	c.Request = httptest.NewRequestWithContext(context.WithValue(t.Context(), conf.ApiUrlKey, base), "GET", "/", nil)
	s := &model.Sharing{SharingDB: &model.SharingDB{ID: "公开", Pwd: "a +&=#%中文"}}
	obj := &model.ObjThumb{
		Object:    model.Object{Name: "file #2%.jpg"},
		Thumbnail: model.Thumbnail{Thumbnail: base + "/d/private/file?type=thumb&sign=private"},
	}
	for raw, path := range map[string]string{
		sharingThumbnail(c, s, "dir", obj, false):           "/box/sd/公开/dir/file #2%.jpg",
		sharingURL(c, s, "/sad", "one #.zip", url.Values{}): "/box/sad/公开/one #.zip",
		sharingURL(c, s, "/sd", "", url.Values{}):           "/box/sd/公开/",
	} {
		link, err := url.Parse(raw)
		if err != nil || link.Path != path || link.Query().Get("pwd") != s.Pwd || link.Query().Has("sign") {
			t.Errorf("unexpected share link %q for %q", raw, path)
		}
	}
	obj.Thumbnail.Thumbnail = "https://cdn.example.test/image.jpg"
	if got := sharingThumbnail(c, s, "dir", obj, false); got != obj.Thumb() {
		t.Errorf("external thumbnail was changed: %q", got)
	}
}

func TestSharingScopeAndEdits(t *testing.T) {
	user := &model.User{Username: "owner", BasePath: "/batch", Permission: 1<<14 | 1<<15}
	router := gin.New()
	router.POST("/create", CreateSharing)
	router.POST("/update", UpdateSharing)
	root, run := localHandlerTest(t, user, router)
	if err := op.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{"small": "12", "large": "123456789", "dst/item": "private"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	run(t, "/create", `{"id":"empty","files":["/batch/small",""]}`, 400)
	run(t, "/create", `{"id":"duplicate","files":["/batch/small","/batch/dst/small"]}`, 400)
	run(t, "/create", `{"id":"unrelated","files":["/other"]}`, 403)
	run(t, "/create", `{"id":"negative","files":["/batch/small"],"max_accessed":-1}`, 400)
	run(t, "/create", `{"id":"single","files":["/batch/dst/item"]}`, 200)
	run(t, "/create", `{"id":"multi","files":["/batch/small","/batch/large","/batch/dst"],"order_by":"size","order_direction":"DESC"}`, 200)
	run(t, "/create", `{"id":"folder","files":["/batch"]}`, 200)
	run(t, "/create", `{"id":"folder","files":["/batch/dst"]}`, 409)
	run(t, "/update", `{"id":"folder","new_id":"multi","files":["/batch/dst"],"pwd":"changed"}`, 409)
	original, err := db.GetSharingById("folder")
	if err != nil || original.FilesRaw != `["/batch"]` || original.Pwd != "" {
		t.Fatalf("collision changed share: %+v, %v", original, err)
	}
	run(t, "/update", `{"id":"folder","new_id":"renamed","files":["/batch"],"remark":"saved"}`, 200)
	if _, err := db.GetSharingById("folder"); err == nil {
		t.Fatal("previous share ID still exists")
	}
	saved, err := db.GetSharingById("renamed")
	if err != nil || saved.Remark != "saved" {
		t.Fatalf("renamed share: %+v, %v", saved, err)
	}

	// Old shares persisted the upper-case sort direction.
	if err := op.UpdateSharing("multi", &model.Sharing{
		SharingDB: &model.SharingDB{ID: "multi", Sort: model.Sort{OrderBy: "size", OrderDirection: "DESC"}},
		Creator:   user, Files: []string{"/batch/small", "/batch/large", "/batch/dst"},
	}); err != nil {
		t.Fatal(err)
	}
	args := model.SharingListArgs{Refresh: true}
	if _, _, err := sharing.Get(t.Context(), "single", "/", args); err != nil {
		t.Fatal(err)
	}
	restrict := func(path string) {
		t.Helper()
		meta := &model.Meta{Path: path, ReadUsers: []uint{user.ID + 1}, ReadUsersSub: true}
		if err := op.CreateMeta(meta); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := op.DeleteMetaById(meta.ID); err != nil {
				t.Error(err)
			}
		})
	}
	restrict("/batch/dst")
	if _, _, err := sharing.Get(t.Context(), "single", "/", args); !errors.Is(err, errs.PermissionDenied) {
		t.Fatalf("revoked file: %v", err)
	}
	run(t, "/create", `{"id":"private","files":["/batch/dst/item"]}`, 403)
	run(t, "/update", `{"id":"multi","files":["/batch/dst/item"]}`, 403)
	_, visible, err := sharing.List(t.Context(), "multi", "/", args)
	if err != nil || len(visible) != 2 || visible[0].GetName() != "large" || visible[1].GetName() != "small" {
		t.Fatalf("readable files in descending order: %v, %v", visible, err)
	}
	restrict("/batch/LARGE")
	for _, id := range []string{"renamed", "multi"} {
		_, visible, err := sharing.List(t.Context(), id, "/", args)
		if err != nil || len(visible) != 1 || visible[0].GetName() != "small" {
			t.Errorf("%s after revocation: %v, %v", id, visible, err)
		}
	}
}

func TestSharingBasePathChange(t *testing.T) {
	user := &model.User{Username: "owner", BasePath: "/batch", Permission: 1<<14 | 1<<15}
	router := gin.New()
	router.POST("/create", CreateSharing)
	root, run := localHandlerTest(t, user, router)
	if err := os.Mkdir(filepath.Join(root, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := op.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	run(t, "/create", `{"id":"mixed","files":["/batch/src","/batch/dst"]}`, 200)
	run(t, "/create", `{"id":"kept","files":["/batch/dst"]}`, 200)
	args := model.SharingListArgs{Refresh: true}
	if _, visible, err := sharing.List(t.Context(), "mixed", "/", args); err != nil || len(visible) != 2 {
		t.Fatalf("initial share: %v, %v", visible, err)
	}
	user.BasePath = "/batch/dst"
	if err := op.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sharing.Get(t.Context(), "kept", "/", args); err != nil {
		t.Fatalf("in-scope share: %v", err)
	}
	// A synthetic root must not advertise entries that can't be opened.
	for _, path := range []string{"/", "/dst"} {
		if _, _, err := sharing.Get(t.Context(), "mixed", path, args); !errors.Is(err, errs.InvalidSharing) {
			t.Errorf("get %q after base change: %v", path, err)
		}
		if _, _, err := sharing.List(t.Context(), "mixed", path, args); !errors.Is(err, errs.InvalidSharing) {
			t.Errorf("list %q after base change: %v", path, err)
		}
	}
}
