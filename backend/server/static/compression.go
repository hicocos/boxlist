package static

import (
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func acceptsGzip(header string) bool {
	for item := range strings.SplitSeq(header, ",") {
		encoding, params, hasParams := strings.Cut(item, ";")
		if !strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
			continue
		}
		if !hasParams {
			return true
		}
		key, value, _ := strings.Cut(params, "=")
		q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
	}
	return false
}

// Only Vite's immutable assets have precompressed siblings. Let StaticFS
// handle ranges, older builds and clients asking for the identity encoding.
func precompressedAssets(files http.FileSystem) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("filepath")
		switch path.Ext(name) {
		case ".js", ".css", ".wasm":
		default:
			return
		}
		c.Writer.Header().Add("Vary", "Accept-Encoding")
		if c.GetHeader("Range") != "" || !acceptsGzip(c.GetHeader("Accept-Encoding")) {
			return
		}
		file, err := files.Open(name + ".gz")
		if err != nil {
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.IsDir() {
			return
		}
		c.Header("Content-Encoding", "gzip")
		c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
		http.ServeContent(c.Writer, c.Request, name, info.ModTime(), file)
		c.Abort()
	}
}
