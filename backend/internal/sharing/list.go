package sharing

import (
	"context"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/pkg/errors"
)

func list(ctx context.Context, sid, path string, args model.SharingListArgs) (*model.Sharing, []model.Obj, error) {
	sharing, err := op.GetSharingById(sid, args.Refresh)
	if err != nil {
		return nil, nil, errors.WithStack(errs.SharingNotFound)
	}
	if !op.SharingValidFor(sharing, args.VisitorIP) {
		return sharing, nil, errors.WithStack(errs.InvalidSharing)
	}
	if !sharing.Verify(args.Pwd) {
		return sharing, nil, errors.WithStack(errs.WrongShareCode)
	}
	path = utils.FixAndCleanPath(path)
	ctx = context.WithValue(ctx, conf.UserKey, sharing.Creator)
	var objs []model.Obj
	if len(sharing.Files) == 1 || path != "/" {
		unwrapPath, meta, err := ResolvePath(sharing, path)
		if err != nil {
			return nil, nil, errors.WithMessage(err, "failed get sharing unwrap path")
		}
		ctx = context.WithValue(ctx, conf.MetaKey, meta)
		objs, err = fs.List(ctx, unwrapPath, &fs.ListArgs{Refresh: args.Refresh})
		if err != nil {
			return nil, nil, errors.WithMessage(err, "failed list sharing")
		}
	} else {
		// The multi-file root combines objects from different directories.
		objs = make([]model.Obj, 0, len(sharing.Files))
		for _, f := range sharing.Files {
			if f == "/" {
				continue
			}
			if _, err := CheckPath(sharing.Creator, f); err != nil {
				if errors.Is(err, errs.PermissionDenied) {
					continue
				}
				return nil, nil, err
			}
			obj, err := fs.Get(ctx, f, &fs.GetArgs{NoLog: true})
			if err == nil {
				objs = append(objs, obj)
			}
		}
	}
	model.SortFiles(objs, sharing.OrderBy, sharing.OrderDirection)
	model.ExtractFolder(objs, sharing.ExtractFolder)
	return sharing, objs, nil
}
