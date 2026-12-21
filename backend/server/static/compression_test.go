package static

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestPrecompressedAssets(t *testing.T) {
	files := http.FS(fstest.MapFS{
		"app.js":      {Data: []byte("original")},
		"app.js.gz":   {Data: []byte("encoded")},
		"app.wasm":    {Data: []byte("binary")},
		"app.wasm.gz": {Data: []byte("wasm")},
		"legacy.css":  {Data: []byte("legacy")},
	})
	r := gin.New()
	r.Group("/base/assets", precompressedAssets(files)).StaticFS("/", files)
	for _, tt := range []struct {
		method, file, accept, byteRange string
		status                          int
		encoding, body                  string
	}{
		{"GET", "app.js", "br, gzip, deflate", "", 200, "gzip", "encoded"},
		{"GET", "app.js", "GZip; q=0.4", "", 200, "gzip", "encoded"},
		{"GET", "app.js", "gzip;q=0, *", "", 200, "", "original"},
		{"GET", "app.js", "", "", 200, "", "original"},
		{"GET", "app.js", "gzip", "bytes=1-3", 206, "", "rig"},
		{"HEAD", "app.js", "gzip", "", 200, "gzip", ""},
		{"GET", "legacy.css", "gzip", "", 200, "", "legacy"},
		{"GET", "app.wasm", "gzip", "", 200, "gzip", "wasm"},
	} {
		req := httptest.NewRequest(tt.method, "/base/assets/"+tt.file+"?v=1", nil)
		req.Header.Set("Accept-Encoding", tt.accept)
		req.Header.Set("Range", tt.byteRange)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tt.status || w.Header().Get("Vary") != "Accept-Encoding" ||
			w.Header().Get("Content-Encoding") != tt.encoding || w.Body.String() != tt.body {
			t.Errorf("%+v: %d %v %q", tt, w.Code, w.Header(), w.Body.String())
		}
		if tt.method == "HEAD" && w.Header().Get("Content-Length") != "7" {
			t.Errorf("HEAD content length: %s", w.Header().Get("Content-Length"))
		}
		if tt.file == "app.wasm" && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/wasm") {
			t.Errorf("wrong WASM type: %s", w.Header().Get("Content-Type"))
		}
	}
}
