package local

import (
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func canReplaceUpload(dst, staged string, info fs.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	old := info.Sys().(*syscall.Stat_t)
	if old.Nlink != 1 {
		return false
	}
	var next unix.Stat_t
	if err := unix.Stat(staged, &next); err != nil || next.Uid != old.Uid || next.Gid != old.Gid {
		return false
	}
	// Retain ACLs, extended attributes and special permissions on their inode.
	attrs, err := unix.Listxattr(dst, nil)
	return err == nil && attrs == 0 && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}
