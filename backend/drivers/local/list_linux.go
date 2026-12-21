package local

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"golang.org/x/sys/unix"
)

// Readdir plus times.Stat normally reads each file twice. statx can return
// both the directory entry's attributes and its optional birth time.
func (d *Local) listDir(ctx context.Context, fullPath, reqPath string) ([]model.Obj, error) {
	dir, err := os.Open(fullPath)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	files := make([]model.Obj, 0, len(names))
	fd := int(dir.Fd())
	const required = unix.STATX_TYPE | unix.STATX_SIZE | unix.STATX_MTIME
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isStagingDir(fullPath, name) || (!d.ShowHidden && isHidden(name, fullPath)) {
			continue
		}
		var st unix.Statx_t
		err := unix.Statx(fd, name, unix.AT_SYMLINK_NOFOLLOW, required|unix.STATX_BTIME, &st)
		if err == unix.ENOENT {
			continue // disappeared after readdir, as in os.File.Readdir
		}
		if err != nil || st.Mask&required != required {
			// Older kernels, sandbox policies and some filesystems lack statx.
			return d.listDirPortable(ctx, fullPath, reqPath)
		}
		obj := model.Object{
			Name:     name,
			Path:     filepath.Join(fullPath, name),
			Modified: time.Unix(st.Mtime.Sec, int64(st.Mtime.Nsec)),
			Size:     int64(st.Size),
			IsFolder: st.Mode&unix.S_IFMT == unix.S_IFDIR,
		}
		if st.Mode&unix.S_IFMT == unix.S_IFLNK {
			// Keep the link's size and mtime, but use the target's directory
			// flag and birth time. Broken links are still listed.
			var target unix.Statx_t
			if unix.Statx(fd, name, 0, unix.STATX_TYPE|unix.STATX_BTIME, &target) == nil {
				obj.IsFolder = target.Mode&unix.S_IFMT == unix.S_IFDIR
			}
			st = target
		}
		if st.Mask&unix.STATX_BTIME != 0 {
			obj.Ctime = time.Unix(st.Btime.Sec, int64(st.Btime.Nsec))
		}
		files = append(files, d.listObject(ctx, reqPath, obj))
	}
	return files, nil
}
