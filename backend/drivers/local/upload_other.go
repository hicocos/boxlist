//go:build !linux

package local

import "io/fs"

func canReplaceUpload(_, _ string, _ fs.FileInfo) bool { return false }
