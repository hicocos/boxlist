package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	stdpath "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/sign"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/OpenListTeam/times"
	log "github.com/sirupsen/logrus"
	_ "golang.org/x/image/webp"
)

type Local struct {
	model.Storage
	Addition
	mkdirPerm int32

	// directory size data
	directoryMap DirectoryMap

	// zero means no limit
	thumbConcurrency int
	thumbTokenBucket TokenBucket

	// video thumb position
	videoThumbPos             float64
	videoThumbPosIsPercentage bool
}

func (d *Local) Config() driver.Config {
	return config
}

func (d *Local) Init(ctx context.Context) error {
	if d.MkdirPerm == "" {
		d.mkdirPerm = 0o777
	} else {
		v, err := strconv.ParseUint(d.MkdirPerm, 8, 32)
		if err != nil {
			return err
		}
		d.mkdirPerm = int32(v)
	}
	if !utils.Exists(d.GetRootPath()) {
		return fmt.Errorf("root folder %s not exists", d.GetRootPath())
	}
	if !filepath.IsAbs(d.GetRootPath()) {
		abs, err := filepath.Abs(d.GetRootPath())
		if err != nil {
			return err
		}
		d.Addition.RootFolderPath = abs
	}
	if d.DirectorySize {
		if err := d.directoryMap.reset(filepath.Clean(d.GetRootPath())); err != nil {
			return err
		}
	} else {
		d.directoryMap.reset("")
	}
	if d.ThumbCacheFolder != "" && !utils.Exists(d.ThumbCacheFolder) {
		err := os.MkdirAll(d.ThumbCacheFolder, os.FileMode(d.mkdirPerm))
		if err != nil {
			return err
		}
	}
	if d.ThumbConcurrency != "" {
		v, err := strconv.ParseUint(d.ThumbConcurrency, 10, 32)
		if err != nil {
			return err
		}
		d.thumbConcurrency = int(v)
	}
	if d.thumbConcurrency == 0 {
		d.thumbTokenBucket = NewNopTokenBucket()
	} else {
		d.thumbTokenBucket = NewStaticTokenBucketWithMigration(d.thumbTokenBucket, d.thumbConcurrency)
	}
	// Check the VideoThumbPos value
	if d.VideoThumbPos == "" {
		d.VideoThumbPos = "20%"
	}
	if strings.HasSuffix(d.VideoThumbPos, "%") {
		percentage := strings.TrimSuffix(d.VideoThumbPos, "%")
		val, err := strconv.ParseFloat(percentage, 64)
		if err != nil {
			return fmt.Errorf("invalid video_thumb_pos value: %s, err: %s", d.VideoThumbPos, err)
		}
		if val < 0 || val > 100 {
			return fmt.Errorf("invalid video_thumb_pos value: %s, the precentage must be a number between 0 and 100", d.VideoThumbPos)
		}
		d.videoThumbPosIsPercentage = true
		d.videoThumbPos = val / 100
	} else {
		val, err := strconv.ParseFloat(d.VideoThumbPos, 64)
		if err != nil {
			return fmt.Errorf("invalid video_thumb_pos value: %s, err: %s", d.VideoThumbPos, err)
		}
		if val < 0 {
			return fmt.Errorf("invalid video_thumb_pos value: %s, the time must be a positive number", d.VideoThumbPos)
		}
		d.videoThumbPosIsPercentage = false
		d.videoThumbPos = val
	}
	return nil
}

func (d *Local) Drop(ctx context.Context) error {
	return nil
}

func (d *Local) GetAddition() driver.Additional {
	return &d.Addition
}

func (d *Local) List(ctx context.Context, dir model.Obj, args model.ListArgs) ([]model.Obj, error) {
	if d.DirectorySize && args.Refresh {
		d.directoryMap.RecalculateDirSize()
	}
	return d.listDir(ctx, dir.GetPath(), args.ReqPath)
}

func (d *Local) listDirPortable(ctx context.Context, fullPath, reqPath string) ([]model.Obj, error) {
	rawFiles, err := readDir(fullPath)
	if err != nil {
		return nil, err
	}
	files := make([]model.Obj, 0, len(rawFiles))
	for _, f := range rawFiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if d.ShowHidden || !isHidden(f.Name(), fullPath) {
			files = append(files, d.FileInfoToObj(ctx, f, reqPath, fullPath))
		}
	}
	return files, nil
}

func (d *Local) FileInfoToObj(ctx context.Context, f fs.FileInfo, reqPath string, fullPath string) model.Obj {
	obj := model.Object{
		Path: filepath.Join(fullPath, f.Name()), Name: f.Name(),
		Modified: f.ModTime(), Size: f.Size(),
		IsFolder: f.IsDir() || isSymlinkDir(f, fullPath),
	}
	if t, err := times.Stat(obj.Path); err == nil && t.HasBirthTime() {
		obj.Ctime = t.BirthTime()
	}
	return d.listObject(ctx, reqPath, obj)
}

func (d *Local) listObject(ctx context.Context, reqPath string, obj model.Object) model.Obj {
	if obj.IsFolder {
		obj.Size = 0
		if node, ok := d.directoryMap.Get(obj.Path); ok {
			obj.Size = node.fileSum + node.directorySum
		}
	}
	file := &model.ObjThumb{Object: obj}
	if d.Thumbnail && d.supportsThumbnail(obj.Name) {
		thumb := common.GetApiUrl(ctx) + stdpath.Join("/d", reqPath, obj.Name)
		file.Thumbnail.Thumbnail = utils.EncodePath(thumb, true) + "?type=thumb&sign=" + sign.Sign(stdpath.Join(reqPath, obj.Name))
	}
	return file
}

func (d *Local) Get(ctx context.Context, path string) (model.Obj, error) {
	path = filepath.Join(d.GetRootPath(), path)
	f, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errs.ObjectNotFound
		}
		return nil, err
	}
	isFolder := f.IsDir() || isSymlinkDir(f, path)
	size := f.Size()
	if isFolder {
		node, ok := d.directoryMap.Get(path)
		if ok {
			size = node.fileSum + node.directorySum
		}
	} else {
		size = f.Size()
	}
	var ctime time.Time
	t, err := times.Stat(path)
	if err == nil {
		if t.HasBirthTime() {
			ctime = t.BirthTime()
		}
	}
	file := model.Object{
		Path:     path,
		Name:     f.Name(),
		Modified: f.ModTime(),
		Ctime:    ctime,
		Size:     size,
		IsFolder: isFolder,
	}
	return &file, nil
}

func (d *Local) Link(ctx context.Context, file model.Obj, args model.LinkArgs) (*model.Link, error) {
	fullPath := file.GetPath()
	link := &model.Link{}
	var MFile model.File
	if args.Type == "thumb" && utils.Ext(file.GetName()) != "svg" {
		var buf *bytes.Buffer
		var thumbPath *string
		err := d.thumbTokenBucket.Do(ctx, func() error {
			var err error
			buf, thumbPath, err = d.getThumb(ctx, file)
			return err
		})
		if err != nil {
			return nil, err
		}
		link.Header = http.Header{
			"Content-Type": []string{"image/png"},
		}
		if thumbPath != nil {
			open, err := os.Open(*thumbPath)
			if err != nil {
				return nil, err
			}
			// Get thumbnail file size for Content-Length
			stat, err := open.Stat()
			if err != nil {
				open.Close()
				return nil, err
			}
			link.ContentLength = int64(stat.Size())
			MFile = open
		} else {
			MFile = bytes.NewReader(buf.Bytes())
			link.ContentLength = int64(buf.Len())
		}
	} else {
		open, err := os.Open(fullPath)
		if err != nil {
			return nil, err
		}
		link.ContentLength = file.GetSize()
		MFile = open
	}
	link.SyncClosers.AddIfCloser(MFile)
	link.RangeReader = stream.GetRangeReaderFromMFile(link.ContentLength, MFile)
	link.RequireReference = link.SyncClosers.Length() > 0
	return link, nil
}

func (d *Local) MakeDir(ctx context.Context, parentDir model.Obj, dirName string) error {
	fullPath := filepath.Join(parentDir.GetPath(), dirName)
	err := os.MkdirAll(fullPath, os.FileMode(d.mkdirPerm))
	if err != nil {
		return err
	}
	if d.DirectorySize {
		d.directoryMap.update(parentDir.GetPath())
	}
	return nil
}

func (d *Local) Move(ctx context.Context, srcObj, dstDir model.Obj) error {
	srcPath := srcObj.GetPath()
	dstPath := filepath.Join(dstDir.GetPath(), srcObj.GetName())
	if utils.IsSubPath(srcPath, dstPath) {
		return fmt.Errorf("the destination folder is a subfolder of the source folder")
	}
	err := os.Rename(srcPath, dstPath)
	if isCrossDeviceError(err) {
		// 跨设备移动，变更为移动任务
		return errs.NotImplement
	}
	if err == nil && d.DirectorySize {
		d.directoryMap.update(filepath.Dir(srcPath), filepath.Dir(dstPath))
	}
	return err
}

func (d *Local) Rename(ctx context.Context, srcObj model.Obj, newName string) error {
	srcPath := srcObj.GetPath()
	dstPath := filepath.Join(filepath.Dir(srcPath), newName)
	err := os.Rename(srcPath, dstPath)
	if err != nil {
		return err
	}

	if d.DirectorySize {
		d.directoryMap.update(filepath.Dir(srcPath))
	}

	return nil
}

func (d *Local) Copy(_ context.Context, srcObj, dstDir model.Obj) error {
	srcPath := srcObj.GetPath()
	dstPath := filepath.Join(dstDir.GetPath(), srcObj.GetName())
	if utils.IsSubPath(srcPath, dstPath) {
		return fmt.Errorf("the destination folder is a subfolder of the source folder")
	}
	info, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	// 复制regular文件会返回errs.NotImplement, 转为复制任务
	if err = d.tryCopy(srcPath, dstPath, info); err != nil {
		return err
	}

	if d.DirectorySize {
		d.directoryMap.update(filepath.Dir(dstPath))
	}

	return nil
}

func (d *Local) Remove(ctx context.Context, obj model.Obj) error {
	return d.remove(obj, false)
}

func (d *Local) RemoveEmptyDir(ctx context.Context, obj model.Obj) error {
	return d.remove(obj, true)
}

func (d *Local) IsDirectoryLink(obj model.Obj) (bool, error) {
	info, err := os.Lstat(obj.GetPath())
	if err != nil {
		return false, err
	}
	return !info.IsDir() && isSymlinkDir(info, filepath.Dir(obj.GetPath())), nil
}

// A link or another mount can name the very same file. Copying onto it
// and then cleaning up the source of a move would remove the only copy.
func (d *Local) CheckTransfer(srcPath string, dst driver.Driver, dstPath string) error {
	other, ok := dst.(*Local)
	if !ok {
		return nil
	}
	from := filepath.Join(d.GetRootPath(), srcPath)
	to := filepath.Join(other.GetRootPath(), dstPath)
	source, err := os.Stat(from)
	if err != nil {
		return err
	}
	target, err := os.Stat(to)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if target != nil && os.SameFile(source, target) {
		return fmt.Errorf("%w: source and destination are the same file", errs.PermissionDenied)
	}
	if !source.IsDir() {
		return nil
	}
	from, err = filepath.EvalSymlinks(from)
	if err != nil {
		return err
	}
	if target == nil {
		to = filepath.Dir(to)
	}
	to, err = filepath.EvalSymlinks(to)
	if err != nil {
		return err
	}
	if utils.IsSubPath(from, to) || (target != nil && utils.IsSubPath(to, from)) {
		return fmt.Errorf("%w: source and destination directories overlap", errs.PermissionDenied)
	}
	return nil
}

func (d *Local) remove(obj model.Obj, emptyOnly bool) error {
	var err error
	if utils.SliceContains([]string{"", "delete permanently"}, d.RecycleBinPath) {
		if obj.IsDir() && !emptyOnly {
			err = os.RemoveAll(obj.GetPath())
		} else {
			err = os.Remove(obj.GetPath())
		}
	} else {
		objPath := obj.GetPath()
		objName := obj.GetName()
		var relPath string
		relPath, err = filepath.Rel(d.GetRootPath(), filepath.Dir(objPath))
		if err != nil {
			return err
		}
		recycleBinPath := filepath.Join(d.RecycleBinPath, relPath)
		if !utils.Exists(recycleBinPath) {
			err = os.MkdirAll(recycleBinPath, 0o755)
			if err != nil {
				return err
			}
		}

		dstPath := filepath.Join(recycleBinPath, objName)
		if utils.Exists(dstPath) {
			dstPath = filepath.Join(recycleBinPath, objName+"_"+time.Now().Format("20060102150405"))
		}
		if emptyOnly {
			info, err := os.Lstat(objPath)
			if err != nil {
				return err
			}
			if info.IsDir() {
				// Reserve an empty directory in the bin, then let rmdir check
				// emptiness atomically, including files created during the move.
				if err := os.Mkdir(dstPath, info.Mode().Perm()); err != nil {
					return err
				}
				if err := os.Remove(objPath); err != nil {
					return errors.Join(err, os.Remove(dstPath))
				}
			} else if err := os.Rename(objPath, dstPath); err != nil {
				return err
			}
		} else {
			err = os.Rename(objPath, dstPath)
		}
	}
	if err != nil {
		return err
	}
	if !obj.IsDir() {
		d.removeThumbCache(obj.GetPath())
	}
	if d.DirectorySize {
		d.directoryMap.update(filepath.Dir(obj.GetPath()))
	}

	return nil
}

func (d *Local) Put(ctx context.Context, dstDir model.Obj, stream model.FileStreamer, up driver.UpdateProgress) error {
	dir := dstDir.GetPath()
	fullPath := filepath.Join(dir, stream.GetName())
	stage, err := os.MkdirTemp(dir, uploadDirPrefix)
	if err != nil {
		return err
	}
	activeUploadDirs.Store(stage, struct{}{})
	defer activeUploadDirs.Delete(stage)
	defer os.Remove(stage)
	stagedPath := filepath.Join(stage, "upload")
	out, err := os.Create(stagedPath)
	if err != nil {
		return err
	}
	defer os.Remove(stagedPath)
	size := stream.GetSize()
	err = utils.CopyWithCtx(ctx, out, stream, size, up)
	if err == nil && size >= 0 {
		var written int64
		written, err = out.Seek(0, io.SeekCurrent)
		if err == nil && written != size {
			err = fmt.Errorf("upload size mismatch: received %d bytes, expected %d", written, size)
		}
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = publishUpload(stagedPath, fullPath); err != nil {
		return err
	}
	err = os.Chtimes(fullPath, stream.ModTime(), stream.ModTime())
	if err != nil {
		log.Errorf("[local] failed to change time of %s: %s", fullPath, err)
	}
	d.removeThumbCache(fullPath)
	if d.DirectorySize {
		d.directoryMap.update(dstDir.GetPath())
	}

	return nil
}

func (d *Local) GetDetails(ctx context.Context) (*model.StorageDetails, error) {
	du, err := getDiskUsage(d.RootFolderPath)
	if err != nil {
		return nil, err
	}
	return &model.StorageDetails{
		DiskUsage: du,
	}, nil
}

var _ driver.Driver = (*Local)(nil)
