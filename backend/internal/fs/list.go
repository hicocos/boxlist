package fs

import (
	"context"
	"path"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

// BatchDirectory keeps the readable sources and the names reserved by all
// entries (including hidden objects and mounts) from one storage listing.
type BatchDirectory struct {
	Storage    driver.Driver
	Visible    []model.Obj
	Occupied   map[string]model.Obj
	actualPath string
}

// A recursive operation may be started inside a directory link, before the
// traversal gets a chance to see that link among a parent's children.
func (d *BatchDirectory) CheckRecursiveRoot(ctx context.Context) error {
	links, ok := d.Storage.(driver.DirectoryLinks)
	if !ok {
		return nil
	}
	for dir := d.actualPath; dir != "/"; dir = path.Dir(dir) {
		obj, err := op.GetUnwrap(ctx, d.Storage, dir)
		if err != nil {
			return err
		}
		linked, err := links.IsDirectoryLink(obj)
		if err != nil {
			return err
		}
		if linked {
			return errors.WithMessage(errs.PermissionDenied, "recursive operations cannot follow directory links")
		}
	}
	return nil
}

func ListForBatch(ctx context.Context, dir string) (*BatchDirectory, error) {
	d := &BatchDirectory{}
	objs, err := list(ctx, dir, &ListArgs{Refresh: true}, d)
	if err != nil {
		return nil, err
	}
	d.Visible = objs
	return d, nil
}

func list(ctx context.Context, path string, args *ListArgs, snapshot *BatchDirectory) ([]model.Obj, error) {
	meta, _ := ctx.Value(conf.MetaKey).(*model.Meta)
	user, _ := ctx.Value(conf.UserKey).(*model.User)
	virtualFiles := op.GetStorageVirtualFilesWithDetailsByPath(ctx, path, !args.WithStorageDetails, args.Refresh, "")
	storage, actualPath, err := op.GetStorageAndActualPath(path)
	if err != nil && len(virtualFiles) == 0 {
		// The virtual root exists even before the first storage is mounted.
		// Keep missing subpaths and mounted-driver failures as errors.
		if path == "/" && errors.Is(err, errs.StorageNotFound) {
			return virtualFiles, nil
		}
		return nil, errors.WithMessage(err, "failed get storage")
	}

	var _objs []model.Obj
	if storage != nil {
		_objs, err = op.List(ctx, storage, actualPath, model.ListArgs{
			ReqPath:            path,
			Refresh:            args.Refresh,
			WithStorageDetails: args.WithStorageDetails,
		})
		if err != nil {
			if !args.NoLog {
				log.Errorf("fs/list: %+v", err)
			}
			if len(virtualFiles) == 0 || snapshot != nil {
				return nil, errors.WithMessage(err, "failed get objs")
			}
		}
	}

	if snapshot != nil {
		snapshot.Storage = storage
		snapshot.actualPath = actualPath
		snapshot.Occupied = make(map[string]model.Obj, len(_objs)+len(virtualFiles))
		for _, file := range _objs {
			snapshot.Occupied[file.GetName()] = file
		}
		for _, file := range virtualFiles {
			snapshot.Occupied[file.GetName()] = file
		}
	}
	om := model.NewObjMerge()
	if whetherHide(user, meta, path) {
		om.InitHideReg(meta.Hide)
	}
	objs := om.Merge(_objs, virtualFiles...)
	objs, err = filterReadableObjs(objs, user, path)
	if err == nil && args.WithFolderSizes && user != nil {
		applyFolderSizes(storage, user, path, objs, virtualFiles)
	}
	return objs, err
}

func filterReadableObjs(objs []model.Obj, user *model.User, reqPath string) ([]model.Obj, error) {
	if user == nil || len(objs) == 0 {
		return objs, nil
	}
	parent, restricted, err := op.GetChildReadRules(reqPath)
	if err != nil {
		return nil, err
	}
	deniedByParent := parent != nil && parent.ReadUsersSub && !common.CanRead(user, parent, reqPath)
	if !deniedByParent && len(restricted) == 0 {
		return objs, nil
	}
	// Merge owns this slice, so filtering cannot change the driver's cache.
	result := objs[:0]
	for _, obj := range objs {
		if !deniedByParent && !restricted[utils.FoldPath(obj.GetName())] {
			result = append(result, obj)
			continue
		}
		objPath := path.Join(reqPath, obj.GetName())
		meta, err := op.GetNearestMeta(objPath)
		if err != nil && !errors.Is(err, errs.MetaNotFound) {
			return nil, err
		}
		if common.CanRead(user, meta, objPath) {
			result = append(result, obj)
		}
	}
	clear(objs[len(result):])
	return result, nil
}

func whetherHide(user *model.User, meta *model.Meta, path string) bool {
	// if is admin, don't hide
	if user == nil || user.CanSeeHides() {
		return false
	}
	// if meta is nil, don't hide
	if meta == nil {
		return false
	}
	// if meta.Hide is empty, don't hide
	if meta.Hide == "" {
		return false
	}
	// if meta doesn't apply to sub_folder, don't hide
	if !common.MetaCoversPath(meta.Path, path, meta.HSub) {
		return false
	}
	// if is guest, hide
	return true
}
