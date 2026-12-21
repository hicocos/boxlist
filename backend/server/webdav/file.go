// Copyright 2014 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package webdav

import (
	"context"
	"net/http"
	"path"
	"path/filepath"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/pkg/errors"
)

// slashClean is equivalent to but slightly more efficient than
// path.Clean("/" + name).
func slashClean(name string) string {
	if name == "" || name[0] != '/' {
		name = "/" + name
	}
	return path.Clean(name)
}

func operationError(err error) (int, error) {
	switch {
	case errors.Is(err, errs.PermissionDenied):
		return http.StatusForbidden, err
	case errs.IsObjectNotFound(err):
		return http.StatusNotFound, err
	default:
		return http.StatusInternalServerError, err
	}
}

// WebDAV names the destination resource, including its final filename.
func transferFiles(r *http.Request, src, dst string) (int, error) {
	ctx := r.Context()
	user := ctx.Value(conf.UserKey).(*model.User)
	moving := r.Method == "MOVE"
	mask := model.NoCopy
	if moving {
		mask = 0
		if path.Dir(src) != path.Dir(dst) {
			if !user.CanMove() {
				return http.StatusForbidden, errs.PermissionDenied
			}
			mask |= model.NoMove
		}
		if path.Base(src) != path.Base(dst) {
			if !user.CanRename() {
				return http.StatusForbidden, errs.PermissionDenied
			}
			mask |= model.NoRename
		}
		if err := common.CheckWritePath(user, src, false); err != nil {
			return operationError(err)
		}
	} else if !user.CanCopy() {
		return http.StatusForbidden, errs.PermissionDenied
	}
	password, _ := ctx.Value(conf.MetaPassKey).(string)
	for _, name := range []string{path.Dir(src), src} {
		meta, err := op.GetNearestMeta(name)
		if err != nil && !errors.Is(err, errs.MetaNotFound) {
			return operationError(err)
		}
		if !common.CanAccess(user, meta, name, password) {
			return http.StatusForbidden, errs.PermissionDenied
		}
	}
	if err := common.CheckWritePath(user, dst, false); err != nil {
		return operationError(err)
	}
	obj, err := fs.Get(ctx, src, &fs.GetArgs{NoLog: true})
	if err != nil {
		return operationError(err)
	}
	if model.ObjHasMask(obj, mask|model.Virtual) {
		return http.StatusForbidden, errs.PermissionDenied
	}
	shallow := !moving && obj.IsDir() && r.Header.Get("Depth") == "0"
	if obj.IsDir() && !shallow {
		if err := common.CheckDescendantAccess(user, src, common.CanRead); err != nil {
			return operationError(err)
		}
	}
	parent, err := fs.Get(ctx, path.Dir(dst), &fs.GetArgs{NoLog: true})
	if err != nil && !errs.IsObjectNotFound(err) {
		return operationError(err)
	}
	if parent == nil || !parent.IsDir() {
		return http.StatusConflict, errInvalidDestination
	}
	if model.ObjHasMask(parent, model.NoWrite) {
		return http.StatusForbidden, errs.PermissionDenied
	}
	target, err := fs.Get(ctx, dst, &fs.GetArgs{NoLog: true})
	if err != nil && !errs.IsObjectNotFound(err) {
		return operationError(err)
	}
	if target != nil {
		if model.ObjHasMask(target, model.NoWrite|model.Virtual) {
			return http.StatusForbidden, errs.PermissionDenied
		}
		if r.Header.Get("Overwrite") == "F" {
			return http.StatusPreconditionFailed, nil
		}
		// Directory transfers merge children on some providers. Never
		// silently merge or delete an existing collection to replace it.
		if obj.IsDir() || target.IsDir() {
			return http.StatusConflict, errInvalidDestination
		}
	}
	if shallow {
		err = fs.MakeDir(ctx, dst)
	} else {
		err = fs.TransferTo(ctx, src, dst, moving)
	}
	if err != nil {
		return operationError(err)
	}
	if target != nil {
		return http.StatusNoContent, nil
	}
	return http.StatusCreated, nil
}

// walkFS traverses filesystem fs starting at name up to depth levels.
//
// Allowed values for depth are 0, 1 or infiniteDepth. For each visited node,
// walkFS calls walkFn. If a visited file system node is a directory and
// walkFn returns path.SkipDir, walkFS will skip traversal of this node.
func walkFS(ctx context.Context, depth int, name string, info model.Obj, walkFn func(reqPath string, info model.Obj, err error) error) error {
	// This implementation is based on Walk's code in the standard path/path package.
	err := walkFn(name, info, nil)
	if err != nil {
		if info.IsDir() && err == filepath.SkipDir {
			return nil
		}
		return err
	}
	if !info.IsDir() || depth == 0 {
		return nil
	}
	if depth == 1 {
		depth = 0
	}
	meta, _ := op.GetNearestMeta(name)
	// Read directory names.
	objs, err := fs.List(context.WithValue(ctx, conf.MetaKey, meta), name, &fs.ListArgs{})
	//f, err := fs.OpenFile(ctx, name, os.O_RDONLY, 0)
	//if err != nil {
	//	return walkFn(name, info, err)
	//}
	//fileInfos, err := f.Readdir(0)
	//f.Close()
	if err != nil {
		return walkFn(name, info, err)
	}

	for _, fileInfo := range objs {
		filename := path.Join(name, fileInfo.GetName())
		if err != nil {
			if err := walkFn(filename, fileInfo, err); err != nil && err != filepath.SkipDir {
				return err
			}
		} else {
			err = walkFS(ctx, depth, filename, fileInfo, walkFn)
			if err != nil {
				if !fileInfo.IsDir() || err != filepath.SkipDir {
					return err
				}
			}
		}
	}
	return nil
}
