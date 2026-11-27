package webdav

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestDAVResponses(t *testing.T) {
	oldConf := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = oldConf })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db.Init(database)
	t.Cleanup(db.Close)
	root := t.TempDir()
	addition, err := json.Marshal(local.Addition{RootPath: driver.RootPath{RootFolderPath: root}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := op.CreateStorage(t.Context(), model.Storage{MountPath: "/docs", Driver: "Local", Addition: string(addition)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.DeleteStorageById(context.Background(), id); err != nil {
			t.Error(err)
		}
	})
	user := &model.User{BasePath: "/", Role: model.ADMIN, Permission: -1}
	dav := Handler{Prefix: "/dav", LockSystem: NewMemLS()}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dav.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), conf.UserKey, user)))
	})
	srv := httptest.NewServer(serve)
	defer srv.Close()
	request := func(t *testing.T, method, path, body string, headers http.Header, status int) (http.Header, string) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+"/dav/docs"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = headers
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%s %s: status %d, body %q, read error %v", method, path, resp.StatusCode, data, err)
		}
		return resp.Header, string(data)
	}

	t.Run("collection capabilities", func(t *testing.T) {
		header, body := request(t, "OPTIONS", "", "", nil, http.StatusOK)
		if header.Get("DAV") != "1, 2" || header.Get("MS-Author-Via") != "DAV" ||
			!slices.Contains(strings.Split(header.Get("Allow"), ", "), "HEAD") || body != "" {
			t.Errorf("unexpected OPTIONS response: %v, body %q", header, body)
		}
	})
	t.Run("collection HEAD", func(t *testing.T) {
		rec := httptest.NewRecorder()
		serve.ServeHTTP(rec, httptest.NewRequest("HEAD", "/dav/docs", nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "0" ||
			rec.Header().Get("Content-Type") != "httpd/unix-directory" || rec.Body.Len() != 0 {
			t.Errorf("unexpected HEAD response: %d %v, body %q", rec.Code, rec.Header(), rec.Body.String())
		}
	})
	t.Run("create and conditional replace", func(t *testing.T) {
		header, body := request(t, "PUT", "/file.txt", "first", nil, http.StatusCreated)
		etag := header.Get("ETag")
		if etag == "" || body != "" {
			t.Fatalf("unexpected create response: %v, body %q", header, body)
		}
		header, body = request(t, "PUT", "/file.txt", "second value", http.Header{"If-Match": {etag}}, http.StatusNoContent)
		if header.Get("ETag") == "" || body != "" {
			t.Fatalf("unexpected replace response: %v, body %q", header, body)
		}
		request(t, "PUT", "/file.txt", "third", http.Header{"If-Match": {etag}}, http.StatusPreconditionFailed)
		if data, err := os.ReadFile(filepath.Join(root, "file.txt")); err != nil || string(data) != "second value" {
			t.Fatalf("stored file %q, read error %v", data, err)
		}
	})
	t.Run("lock and refresh", func(t *testing.T) {
		const info = `<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`
		h, body := request(t, "LOCK", "", info, nil, http.StatusOK)
		token := h.Get("Lock-Token")
		if token == "" {
			t.Fatal("missing Lock-Token")
		}
		checkLock := func(header http.Header, body, timeout string) {
			t.Helper()
			var prop struct {
				Timeout string `xml:"lockdiscovery>activelock>timeout"`
				Token   string `xml:"lockdiscovery>activelock>locktoken>href"`
			}
			if err := xml.Unmarshal([]byte(body), &prop); err != nil {
				t.Fatal(err)
			}
			if header.Get("Content-Type") != "application/xml; charset=utf-8" ||
				"<"+prop.Token+">" != token || prop.Timeout != timeout {
				t.Errorf("unexpected lock response: %v, data %+v", header, prop)
			}
		}
		checkLock(h, body, "Infinite")
		h, body = request(t, "LOCK", "", "", http.Header{"If": {"(" + token + ")"}, "Timeout": {"Second-60"}}, http.StatusOK)
		checkLock(h, body, "Second-60")
		request(t, "UNLOCK", "", "", http.Header{"Lock-Token": {token}}, http.StatusNoContent)
	})
}
