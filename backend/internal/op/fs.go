package op

import (
	"context"
	"crypto/rand"
	stdpath "path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/singleflight"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"golang.org/x/time/rate"
)

var listG singleflight.Group[[]model.Obj]

// List files in storage, not contains virtual file
func List(ctx context.Context, storage driver.Driver, path string, args model.ListArgs) ([]model.Obj, error) {
	return list(ctx, storage, path, args, nil)
}

func list(ctx context.Context, storage driver.Driver, path string, args model.ListArgs, resultValidator func([]model.Obj) error) ([]model.Obj, error) {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil, errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	path = utils.FixAndCleanPath(path)
	log.Debugf("op.List %s", path)
	key := Key(storage, path)
	if !args.Refresh {
		if dirCache, exists := Cache.dirCache.Get(key); exists {
			log.Debugf("use cache when list %s", path)
			objs := dirCache.GetSortedObjects(storage)
			if resultValidator != nil {
				if err := resultValidator(objs); err == nil {
					return objs, nil
				}
			} else {
				return objs, nil
			}
		}
	}

	objs, err := doReadWithContext(ctx, &listG, key, func() ([]model.Obj, error) {
		dir, err := GetUnwrap(ctx, storage, path)
		if err != nil {
			return nil, errors.WithMessage(err, "failed get dir")
		}
		log.Debugf("list dir: %+v", dir)
		if !dir.IsDir() {
			return nil, errors.WithStack(errs.NotFolder)
		}
		observedAt := time.Now()
		files, err := storage.List(ctx, dir, args)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to list objs")
		}
		// warp obj name
		wrapObjsName(storage, files)
		for i := range files {
			files[i] = model.StampObjObservation(files[i], observedAt)
		}
		// sort objs
		if storage.Config().LocalSort {
			model.SortFiles(files, storage.GetStorage().OrderBy, storage.GetStorage().OrderDirection)
		}
		model.ExtractFolder(files, storage.GetStorage().ExtractFolder)

		if !args.SkipHook {
			// call hooks
			go func(reqPath string, files []model.Obj) {
				HandleObjsUpdateHook(context.WithoutCancel(ctx), reqPath, files)
			}(utils.GetFullPath(storage.GetStorage().MountPath, path), files)
		}

		if !storage.Config().NoCache {
			if len(files) > 0 {
				log.Debugf("set cache: %s => %+v", key, files)

				ttl := storage.GetStorage().CacheExpiration

				customCachePolicies := storage.GetStorage().CustomCachePolicies
				if len(customCachePolicies) > 0 {
					for configPolicy := range strings.SplitSeq(customCachePolicies, "\n") {
						pattern, ttlstr, ok := strings.Cut(strings.TrimSpace(configPolicy), ":")
						if !ok {
							log.Warnf("Malformed custom cache policy entry: %s in storage %s for path %s. Expected format: pattern:ttl", configPolicy, storage.GetStorage().MountPath, path)
							continue
						}
						if match, err1 := doublestar.Match(pattern, path); err1 != nil {
							log.Warnf("Invalid glob pattern in custom cache policy: %s, error: %v", pattern, err1)
							continue
						} else if !match {
							continue
						}

						if configTtl, err1 := strconv.ParseInt(ttlstr, 10, 64); err1 == nil {
							ttl = int(configTtl)
							break
						}
					}
				}

				duration := time.Minute * time.Duration(ttl)
				Cache.dirCache.SetWithTTL(key, newDirectoryCache(files), duration)
			} else {
				log.Debugf("del cache: %s", key)
				Cache.deleteDirectoryTree(key)
			}
		}
		return files, nil
	})
	if err != nil {
		return nil, err
	}
	if resultValidator != nil {
		if err := resultValidator(objs); err != nil {
			return nil, err
		}
	}
	return objs, nil
}

// Get object from list of files
func Get(ctx context.Context, storage driver.Driver, path string, excludeTempObj ...bool) (model.Obj, error) {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil, errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	path = utils.FixAndCleanPath(path)
	log.Debugf("op.Get %s", path)

	// is root folder
	if path == "/" {
		if getRooter, ok := storage.(driver.GetRooter); ok {
			rootObj, err := getRooter.GetRoot(ctx)
			if err != nil {
				return nil, errors.WithMessage(err, "failed get root obj")
			}
			return rootObj, nil
		}
		switch r := storage.(type) {
		case driver.IRootId:
			return &model.Object{
				ID:       r.GetRootId(),
				Name:     RootName,
				Modified: storage.GetStorage().Modified,
				IsFolder: true,
				Mask:     model.Locked,
			}, nil
		case driver.IRootPath:
			return &model.Object{
				Path:     r.GetRootPath(),
				Name:     RootName,
				Modified: storage.GetStorage().Modified,
				Mask:     model.Locked,
				IsFolder: true,
			}, nil
		}
		return nil, errors.New("please implement GetRooter or IRootPath or IRootId interface")
	}

	// try get from cache first
	dir, name := stdpath.Split(path)
	dirCache, dirCacheExists := Cache.dirCache.Get(Key(storage, dir))
	refreshList := false
	excludeTemp := utils.IsBool(excludeTempObj...)
	if dirCacheExists {
		if f := dirCache.getObject(storage, name); f != nil {
			if !excludeTemp || !model.ObjHasMask(f, model.Temp) {
				return f, nil
			}
			refreshList = true
		}
	}

	// get the obj directly without list so that we can reduce the io
	if g, ok := storage.(driver.Getter); ok {
		obj, err := g.Get(ctx, path)
		if err == nil {
			return obj, nil
		}
		if !errs.IsNotImplementError(err) && !errs.IsNotSupportError(err) {
			return nil, errors.WithMessage(err, "failed to get obj")
		}
	}

	if !dirCacheExists || refreshList {
		var obj model.Obj
		_, err := list(ctx, storage, dir, model.ListArgs{Refresh: refreshList}, func(objs []model.Obj) error {
			for _, f := range objs {
				if f.GetName() == name {
					if excludeTemp && model.ObjHasMask(f, model.Temp) {
						return errs.ObjectNotFound
					}
					obj = f
					return nil
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if obj != nil {
			return obj, nil
		}
	}
	log.Debugf("cant find obj with name: %s", name)
	return nil, errors.WithStack(errs.ObjectNotFound)
}

func GetUnwrap(ctx context.Context, storage driver.Driver, path string) (model.Obj, error) {
	obj, err := Get(ctx, storage, path, true)
	if err != nil {
		return nil, err
	}
	return model.UnwrapObjName(obj), err
}

var linkG = singleflight.Group[*objWithLink]{}

// Link get link, if is an url. should have an expiry time
func Link(ctx context.Context, storage driver.Driver, path string, args model.LinkArgs) (*model.Link, model.Obj, error) {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil, nil, errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}

	mode := storage.Config().LinkCacheMode
	if mode == -1 {
		mode = storage.(driver.LinkCacheModeResolver).ResolveLinkCacheMode(path)
	}
	typeKey := "proxy/" + args.Type
	if args.Redirect {
		typeKey = "redirect/" + args.Type
	}
	if mode&driver.LinkCacheIP != 0 {
		typeKey += "/" + args.IP
	}
	if mode&driver.LinkCacheUA != 0 {
		typeKey += "/" + args.Header.Get("User-Agent")
	}
	key := Key(storage, path)
	if ol, exists := Cache.linkCache.GetType(key, typeKey); exists {
		if ol.acquire() {
			return ol.link, ol.obj, nil
		}
	}

	fn := func() (*objWithLink, error) {
		file, err := GetUnwrap(ctx, storage, path)
		if err != nil {
			return nil, errors.WithMessage(err, "failed to get file")
		}
		if file.IsDir() {
			return nil, errors.WithStack(errs.NotFile)
		}

		link, err := storage.Link(ctx, file, args)
		if err != nil {
			return nil, errors.Wrapf(err, "failed get link")
		}
		ol, err := admitLink(link, file)
		if err != nil {
			return nil, err
		}
		if ol.policy.expiration != nil {
			Cache.linkCache.SetTypeWithTTL(key, typeKey, ol, *ol.policy.expiration)
		} else {
			Cache.linkCache.SetTypeWithExpirable(key, typeKey, ol, &link.SyncClosers)
		}
		return ol, nil
	}
	for {
		ol, err := doReadWithContext(ctx, &linkG, key+"/"+typeKey, fn)
		if err != nil {
			return nil, nil, err
		}
		if ol.acquire() {
			return ol.link, ol.obj, nil
		}
	}
}

// Other api
func Other(ctx context.Context, storage driver.Driver, args model.FsOtherArgs) (any, error) {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil, errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	o, ok := storage.(driver.Other)
	if !ok {
		return nil, errs.NotImplement
	}
	obj, err := GetUnwrap(ctx, storage, args.Path)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get obj")
	}
	return o.Other(ctx, model.OtherArgs{
		Obj:    obj,
		Method: args.Method,
		Data:   args.Data,
	})
}

var mkdirG singleflight.Group[any]

func MakeDir(ctx context.Context, storage driver.Driver, path string) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	path = utils.FixAndCleanPath(path)
	key := Key(storage, path)
	_, err, _ := mkdirG.Do(key, func() (any, error) {
		// check if dir exists
		f, err := Get(ctx, storage, path)
		if err == nil {
			if f.IsDir() {
				return nil, nil
			}
			return nil, errors.New("file exists")
		}
		if !errs.IsObjectNotFound(err) {
			return nil, errors.WithMessage(err, "failed to check if dir exists")
		}
		parentPath, dirName := stdpath.Split(path)
		if err = MakeDir(ctx, storage, parentPath); err != nil {
			return nil, errors.WithMessagef(err, "failed to make parent dir [%s]", parentPath)
		}
		parentDir, err := GetUnwrap(ctx, storage, parentPath)
		// this should not happen
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to get parent dir [%s]", parentPath)
		}
		if !parentDir.IsDir() {
			return nil, errs.NotFolder
		}
		if model.ObjHasMask(parentDir, model.NoWrite) {
			return nil, errors.WithStack(errs.PermissionDenied)
		}

		var newObj model.Obj
		switch s := storage.(type) {
		case driver.MkdirResult:
			newObj, err = s.MakeDir(ctx, parentDir, dirName)
		case driver.Mkdir:
			err = s.MakeDir(ctx, parentDir, dirName)
		default:
			return nil, errs.NotImplement
		}
		if err != nil && !errs.IsObjectAlreadyExists(err) {
			return nil, errors.WithStack(err)
		}
		if storage.Config().NoCache {
			return nil, nil
		}
		if dirCache, exist := Cache.dirCache.Get(Key(storage, parentPath)); exist {
			if newObj == nil {
				t := time.Now()
				newObj = &model.Object{
					Name:     dirName,
					IsFolder: true,
					Modified: t,
					Ctime:    t,
					Mask:     model.Temp,
				}
			}
			dirCache.UpdateObject("", wrapObjName(storage, newObj))
		}
		return nil, nil
	})
	return err
}

func CheckTransfer(src driver.Driver, srcPath string, dst driver.Driver, dstPath string) error {
	if checker, ok := src.(driver.TransferChecker); ok {
		return checker.CheckTransfer(srcPath, dst, dstPath)
	}
	return nil
}

func Move(ctx context.Context, storage driver.Driver, srcPath, dstDirPath string) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	srcPath = utils.FixAndCleanPath(srcPath)
	if utils.PathEqual(srcPath, "/") {
		return errors.New("move root folder is not allowed")
	}
	srcDirPath := stdpath.Dir(srcPath)
	dstDirPath = utils.FixAndCleanPath(dstDirPath)
	if dstDirPath == srcDirPath {
		return errors.New("move in place")
	}
	srcRawObj, err := Get(ctx, storage, srcPath, true)
	if err != nil {
		return errors.WithMessage(err, "failed to get src object")
	}
	if model.ObjHasMask(srcRawObj, model.NoMove) {
		return errors.WithStack(errs.PermissionDenied)
	}
	if err := CheckTransfer(storage, srcPath, storage, stdpath.Join(dstDirPath, srcRawObj.GetName())); err != nil {
		return err
	}
	srcObj := model.UnwrapObjName(srcRawObj)
	dstDir, err := GetUnwrap(ctx, storage, dstDirPath)
	if err != nil {
		return errors.WithMessage(err, "failed to get dst dir")
	}
	if model.ObjHasMask(dstDir, model.NoWrite) {
		return errors.WithStack(errs.PermissionDenied)
	}

	var newObj model.Obj
	switch s := storage.(type) {
	case driver.MoveResult:
		newObj, err = s.Move(ctx, srcObj, dstDir)
	case driver.Move:
		err = s.Move(ctx, srcObj, dstDir)
	default:
		err = errs.NotImplement
	}
	if err != nil {
		return errors.WithStack(err)
	}

	notifyFileMutation(ctx, storage, srcPath, stdpath.Join(dstDirPath, srcRawObj.GetName()))
	srcKey := Key(storage, srcDirPath)
	dstKey := Key(storage, dstDirPath)
	if !srcRawObj.IsDir() {
		Cache.linkCache.DeleteKey(stdpath.Join(srcKey, srcRawObj.GetName()))
		Cache.linkCache.DeleteKey(stdpath.Join(dstKey, srcRawObj.GetName()))
	}
	if !storage.Config().NoCache {
		if cache, exist := Cache.dirCache.Get(srcKey); exist {
			if srcRawObj.IsDir() {
				Cache.deleteDirectoryTree(stdpath.Join(srcKey, srcRawObj.GetName()))
			}
			cache.RemoveObject(srcRawObj.GetName())
		}
		if cache, exist := Cache.dirCache.Get(dstKey); exist {
			if newObj == nil {
				newObj = &model.ObjWrapMask{Obj: srcRawObj, Mask: model.Temp}
			} else {
				newObj = wrapObjName(storage, newObj)
			}
			cache.UpdateObject(srcRawObj.GetName(), newObj)
		}
	}

	if ctx.Value(conf.SkipHookKey) != nil || !needHandleObjsUpdateHook() {
		return nil
	}
	if !srcObj.IsDir() {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, dstDirPath, false)
	} else {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, stdpath.Join(dstDirPath, srcObj.GetName()), true)
	}
	return nil
}

func Rename(ctx context.Context, storage driver.Driver, srcPath, dstName string) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	srcPath = utils.FixAndCleanPath(srcPath)
	if utils.PathEqual(srcPath, "/") {
		return errors.New("rename root folder is not allowed")
	}
	srcRawObj, err := Get(ctx, storage, srcPath, true)
	if err != nil {
		return errors.WithMessage(err, "failed to get src object")
	}
	if model.ObjHasMask(srcRawObj, model.NoRename) {
		return errors.WithStack(errs.PermissionDenied)
	}
	oldName := srcRawObj.GetName()
	// Some drivers implement rename as copy followed by deletion.
	if oldName == dstName {
		return nil
	}
	srcObj := model.UnwrapObjName(srcRawObj)

	var newObj model.Obj
	switch s := storage.(type) {
	case driver.RenameResult:
		newObj, err = s.Rename(ctx, srcObj, dstName)
	case driver.Rename:
		err = s.Rename(ctx, srcObj, dstName)
	default:
		return errs.NotImplement
	}
	if err != nil {
		return errors.WithStack(err)
	}

	notifyFileMutation(ctx, storage, srcPath, stdpath.Join(stdpath.Dir(srcPath), dstName))
	dirKey := Key(storage, stdpath.Dir(srcPath))
	if !srcRawObj.IsDir() {
		Cache.linkCache.DeleteKey(stdpath.Join(dirKey, oldName))
		Cache.linkCache.DeleteKey(stdpath.Join(dirKey, dstName))
	}
	if !storage.Config().NoCache {
		if cache, exist := Cache.dirCache.Get(dirKey); exist {
			if srcRawObj.IsDir() {
				Cache.deleteDirectoryTree(stdpath.Join(dirKey, oldName))
			}
			if newObj == nil {
				newObj = &model.ObjWrapMask{Obj: &model.ObjWrapName{Name: dstName, Obj: srcObj}, Mask: model.Temp}
			}
			newObj = wrapObjName(storage, newObj)
			cache.UpdateObject(oldName, newObj)
		}
	}

	if ctx.Value(conf.SkipHookKey) != nil || !needHandleObjsUpdateHook() {
		return nil
	}
	dstDirPath := stdpath.Dir(srcPath)
	if !srcObj.IsDir() {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, dstDirPath, false)
	} else {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, stdpath.Join(dstDirPath, srcObj.GetName()), true)
	}
	return nil
}

// Copy Just copy file[s] in a storage
func Copy(ctx context.Context, storage driver.Driver, srcPath, dstDirPath string) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	srcPath = utils.FixAndCleanPath(srcPath)
	dstDirPath = utils.FixAndCleanPath(dstDirPath)
	if dstDirPath == stdpath.Dir(srcPath) {
		return errors.New("copy in place")
	}
	srcRawObj, err := Get(ctx, storage, srcPath, true)
	if err != nil {
		return errors.WithMessage(err, "failed to get src object")
	}
	if err := CheckTransfer(storage, srcPath, storage, stdpath.Join(dstDirPath, srcRawObj.GetName())); err != nil {
		return err
	}
	srcObj := model.UnwrapObjName(srcRawObj)
	dstDir, err := GetUnwrap(ctx, storage, dstDirPath)
	if err != nil {
		return errors.WithMessage(err, "failed to get dst dir")
	}
	if model.ObjHasMask(dstDir, model.NoWrite) {
		return errors.WithStack(errs.PermissionDenied)
	}

	var newObj model.Obj
	switch s := storage.(type) {
	case driver.CopyResult:
		newObj, err = s.Copy(ctx, srcObj, dstDir)
	case driver.Copy:
		err = s.Copy(ctx, srcObj, dstDir)
	default:
		err = errs.NotImplement
	}
	if err != nil {
		return errors.WithStack(err)
	}

	notifyFileMutation(ctx, storage, stdpath.Join(dstDirPath, srcRawObj.GetName()))
	dstKey := Key(storage, dstDirPath)
	if !srcRawObj.IsDir() {
		Cache.linkCache.DeleteKey(stdpath.Join(dstKey, srcRawObj.GetName()))
	}
	if !storage.Config().NoCache {
		if cache, exist := Cache.dirCache.Get(dstKey); exist {
			if newObj == nil {
				newObj = &model.ObjWrapMask{Obj: srcRawObj, Mask: model.Temp}
			} else {
				newObj = wrapObjName(storage, newObj)
			}
			cache.UpdateObject(srcRawObj.GetName(), newObj)
		}
	}

	if ctx.Value(conf.SkipHookKey) != nil || !needHandleObjsUpdateHook() {
		return nil
	}
	if !srcObj.IsDir() {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, dstDirPath, false)
	} else {
		go objsUpdateHook(context.WithoutCancel(ctx), storage, stdpath.Join(dstDirPath, srcObj.GetName()), true)
	}
	return nil
}

func Remove(ctx context.Context, storage driver.Driver, path string) error {
	return remove(ctx, storage, path, false)
}

func RemoveEmptyDir(ctx context.Context, storage driver.Driver, path string) error {
	return remove(ctx, storage, path, true)
}

func remove(ctx context.Context, storage driver.Driver, path string, emptyOnly bool) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	path = utils.FixAndCleanPath(path)
	if utils.PathEqual(path, "/") {
		return errors.New("delete root folder is not allowed")
	}
	rawObj, err := Get(ctx, storage, path, true)
	if err != nil {
		// if object not found, it's ok
		if errs.IsObjectNotFound(err) {
			log.Debugf("%s have been removed", path)
			return nil
		}
		return errors.WithMessage(err, "failed to get object")
	}
	if model.ObjHasMask(rawObj, model.NoRemove) {
		return errors.WithStack(errs.PermissionDenied)
	}
	dirPath := stdpath.Dir(path)

	s, ok := storage.(driver.Remove)
	if !ok {
		return errs.NotImplement
	}
	removeObject := s.Remove
	if emptyOnly {
		if !rawObj.IsDir() {
			return errs.NotFolder
		}
		if strict, ok := storage.(driver.RemoveEmptyDir); ok {
			removeObject = strict.RemoveEmptyDir
		} else {
			children, err := List(ctx, storage, path, model.ListArgs{Refresh: true, SkipHook: true})
			if err != nil {
				return err
			}
			if len(children) != 0 {
				return errors.Errorf("directory [%s] is not empty", path)
			}
		}
	}
	err = removeObject(ctx, model.UnwrapObjName(rawObj))
	if err == nil {
		notifyFileMutation(ctx, storage, path)
		Cache.removeDirectoryObject(storage, dirPath, rawObj)
	}
	return errors.WithStack(err)
}

// Drivers without native overwrite temporarily rename the destination. Only one
// replacement may own that name while it uploads or restores the original.
var overwriteLocks sync.Map

func lockOverwrite(ctx context.Context, key string) (func(), error) {
	done := make(chan struct{})
	for {
		active, busy := overwriteLocks.LoadOrStore(key, done)
		if !busy {
			return func() {
				overwriteLocks.Delete(key)
				close(done)
			}, nil
		}
		select {
		case <-active.(chan struct{}):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func Put(ctx context.Context, storage driver.Driver, dstDirPath string, file model.FileStreamer, up driver.UpdateProgress) error {
	defer func() {
		if err := file.Close(); err != nil {
			log.Errorf("failed to close file streamer, %v", err)
		}
	}()
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	// UrlTree PUT
	if storage.Config().OnlyIndices {
		var link string
		dstDirPath, link = urlTreeSplitLineFormPath(stdpath.Join(dstDirPath, file.GetName()))
		file = &stream.FileStream{Obj: &model.Object{Name: link}, Closers: utils.Closers{file}}
	}
	dstDirPath = utils.FixAndCleanPath(dstDirPath)
	dstPath := stdpath.Join(dstDirPath, file.GetName())
	if storage.Config().NoOverwriteUpload {
		unlock, err := lockOverwrite(ctx, Key(storage, dstPath))
		if err != nil {
			return err
		}
		defer unlock()
	}
	fi, err := GetUnwrap(ctx, storage, dstPath)
	if err != nil && !errs.IsObjectNotFound(err) {
		return errors.WithMessagef(err, "failed to check upload destination [%s]", dstPath)
	}
	if fi != nil && fi.IsDir() {
		return errors.WithMessagef(errs.NotFile, "upload destination [%s]", dstPath)
	}
	err = MakeDir(ctx, storage, dstDirPath)
	if err != nil && !errs.IsObjectAlreadyExists(err) {
		return errors.WithMessagef(err, "failed to make dir [%s]", dstDirPath)
	}
	parentDir, err := GetUnwrap(ctx, storage, dstDirPath)
	// this should not happen
	if err != nil {
		return errors.WithMessagef(err, "failed to get dir [%s]", dstDirPath)
	}
	if model.ObjHasMask(parentDir, model.NoWrite) {
		return errors.WithStack(errs.PermissionDenied)
	}
	// if up is nil, set a default to prevent panic
	if up == nil {
		up = func(p float64) {}
	}

	// 如果小于0，则通过缓存获取完整大小，可能发生于流式上传
	if file.GetSize() < 0 {
		log.Warnf("file size < 0, try to get full size from cache")
		if _, err := file.CacheFullAndWriter(nil, nil); err != nil {
			return errors.WithMessage(err, "failed to cache upload stream")
		}
	}
	var backupPath string
	if fi != nil && storage.Config().NoOverwriteUpload {
		backupName := "openlist-" + rand.Text() + ".openlist_to_delete"
		if err := Rename(ctx, storage, dstPath, backupName); err != nil {
			return err
		}
		backupPath = stdpath.Join(dstDirPath, backupName)
	} else if fi != nil {
		file.SetExist(fi)
	}

	var newObj model.Obj
	switch s := storage.(type) {
	case driver.PutResult:
		newObj, err = s.Put(ctx, parentDir, file, up)
	case driver.Put:
		err = s.Put(ctx, parentDir, file, up)
	default:
		err = errs.NotImplement
	}
	if err == nil {
		Cache.linkCache.DeleteKey(Key(storage, dstPath))
		if !storage.Config().NoCache {
			if cache, exist := Cache.dirCache.Get(Key(storage, dstDirPath)); exist {
				if newObj == nil {
					newObj = &model.Object{
						Name:     file.GetName(),
						Size:     file.GetSize(),
						Modified: file.ModTime(),
						Ctime:    file.CreateTime(),
						Mask:     model.Temp,
					}
				}
				newObj = wrapObjName(storage, newObj)
				cache.UpdateObject(newObj.GetName(), newObj)
			}
		}

		if ctx.Value(conf.SkipHookKey) == nil && needHandleObjsUpdateHook() {
			go objsUpdateHook(context.WithoutCancel(ctx), storage, dstDirPath, false)
		}
	}
	if err == nil {
		notifyFileMutation(ctx, storage, dstPath)
	}
	log.Debugf("put file [%s] done", file.GetName())
	if backupPath != "" {
		cleanupCtx := context.WithoutCancel(ctx)
		if err != nil {
			if restoreErr := Rename(cleanupCtx, storage, backupPath, file.GetName()); restoreErr != nil {
				return errors.Wrapf(err, "original retained at [%s], restore failed: %v", backupPath, restoreErr)
			}
		} else {
			err = Remove(cleanupCtx, storage, backupPath)
		}
	}
	return errors.WithStack(err)
}

func PutURL(ctx context.Context, storage driver.Driver, dstDirPath, dstName, url string) error {
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	dstDirPath = utils.FixAndCleanPath(dstDirPath)
	dstPath := stdpath.Join(dstDirPath, dstName)

	if _, err := Get(ctx, storage, dstPath); err == nil {
		return errors.WithStack(errs.ObjectAlreadyExists)
	}
	err := MakeDir(ctx, storage, dstDirPath)
	if err != nil {
		return errors.WithMessagef(err, "failed to make dir [%s]", dstDirPath)
	}
	dstDir, err := GetUnwrap(ctx, storage, dstDirPath)
	if err != nil {
		return errors.WithMessagef(err, "failed to get dir [%s]", dstDirPath)
	}
	if model.ObjHasMask(dstDir, model.NoWrite) {
		return errors.WithStack(errs.PermissionDenied)
	}
	var newObj model.Obj
	switch s := storage.(type) {
	case driver.PutURLResult:
		newObj, err = s.PutURL(ctx, dstDir, dstName, url)
	case driver.PutURL:
		err = s.PutURL(ctx, dstDir, dstName, url)
	default:
		return errors.WithStack(errs.NotImplement)
	}
	if err == nil {
		Cache.linkCache.DeleteKey(Key(storage, dstPath))
		if !storage.Config().NoCache {
			if cache, exist := Cache.dirCache.Get(Key(storage, dstDirPath)); exist {
				if newObj == nil {
					t := time.Now()
					newObj = &model.Object{
						Name:     dstName,
						Modified: t,
						Ctime:    t,
						Mask:     model.Temp,
					}
				}
				newObj = wrapObjName(storage, newObj)
				cache.UpdateObject(newObj.GetName(), newObj)
			}

			if ctx.Value(conf.SkipHookKey) == nil && needHandleObjsUpdateHook() {
				go objsUpdateHook(context.WithoutCancel(ctx), storage, dstDirPath, false)
			}
		}
	}
	if err == nil {
		notifyFileMutation(ctx, storage, dstPath)
	}
	log.Debugf("put url [%s](%s) done", dstName, url)
	return errors.WithStack(err)
}

func GetDirectUploadTools(storage driver.Driver) []string {
	du, ok := storage.(driver.DirectUploader)
	if !ok {
		return nil
	}
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil
	}
	return du.GetDirectUploadTools()
}

func GetDirectUploadInfo(ctx context.Context, tool string, storage driver.Driver, dstDirPath, dstName string, fileSize int64, overwrite bool) (any, error) {
	du, ok := storage.(driver.DirectUploader)
	if !ok {
		return nil, errors.WithStack(errs.NotImplement)
	}
	if storage.Config().CheckStatus && storage.GetStorage().Status != WORK {
		return nil, errors.WithMessagef(errs.StorageNotInit, "storage status: %s", storage.GetStorage().Status)
	}
	dstDirPath = utils.FixAndCleanPath(dstDirPath)
	dstPath := stdpath.Join(dstDirPath, dstName)
	var err error
	if !overwrite {
		_, err = Get(ctx, storage, dstPath)
		if err == nil {
			return nil, errors.WithStack(errs.ObjectAlreadyExists)
		}
		if !errs.IsObjectNotFound(err) {
			return nil, errors.WithMessage(err, "failed to check if object exists")
		}
	}
	err = MakeDir(ctx, storage, dstDirPath)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to make dir [%s]", dstDirPath)
	}
	dstDir, err := GetUnwrap(ctx, storage, dstDirPath)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get dir [%s]", dstDirPath)
	}
	info, err := du.GetDirectUploadInfo(ctx, tool, dstDir, dstName, fileSize)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return info, nil
}

func objsUpdateHook(ctx context.Context, storage driver.Driver, dirPath string, recursive bool) {
	files, err := List(ctx, storage, dirPath, model.ListArgs{SkipHook: true})
	if err != nil {
		return
	}
	if !recursive {
		HandleObjsUpdateHook(ctx, utils.GetFullPath(storage.GetStorage().MountPath, dirPath), files)
		return
	}
	var limiter *rate.Limiter
	if l, _ := GetSettingItemByKey(conf.HandleHookRateLimit); l != nil {
		if f, e := strconv.ParseFloat(l.Value, 64); e == nil && f > .0 {
			limiter = rate.NewLimiter(rate.Limit(f), 1)
		}
	}
	recursivelyObjsUpdateHook(ctx, storage, dirPath, files, limiter)
}
func recursivelyObjsUpdateHook(ctx context.Context, storage driver.Driver, dirPath string, files []model.Obj, limiter *rate.Limiter) {
	HandleObjsUpdateHook(ctx, utils.GetFullPath(storage.GetStorage().MountPath, dirPath), files)
	for _, f := range files {
		if utils.IsCanceled(ctx) {
			return
		}
		if !f.IsDir() {
			continue
		}
		dstPath := stdpath.Join(dirPath, f.GetName())
		if limiter != nil {
			if err := limiter.Wait(ctx); err != nil {
				return
			}
		}
		files, err := List(ctx, storage, dstPath, model.ListArgs{SkipHook: true})
		if err == nil {
			recursivelyObjsUpdateHook(ctx, storage, dstPath, files, limiter)
		}
	}
}

func needHandleObjsUpdateHook() bool {
	if len(objsUpdateHooks) < 1 {
		return false
	}
	needHandle, _ := GetSettingItemByKey(conf.HandleHookAfterWriting)
	return needHandle != nil && (needHandle.Value == "true" || needHandle.Value == "1")
}

func wrapObjsName(storage driver.Driver, objs []model.Obj) {
	if _, ok := storage.(driver.Getter); !ok {
		model.WrapObjsName(objs)
	}
}
func wrapObjName(storage driver.Driver, obj model.Obj) model.Obj {
	if _, ok := storage.(driver.Getter); !ok {
		return model.WrapObjName(obj)
	}
	return obj
}
