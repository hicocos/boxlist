package sharing

import (
	"context"

	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

// A share supplies its own access code. The creator must still be able to
// read the object under the current base path, read and hidden-file rules.
func CheckPath(creator *model.User, path string) (*model.Meta, error) {
	if !creator.IsAdmin() && !utils.IsSubPath(creator.BasePath, path) {
		return nil, errs.PermissionDenied
	}
	meta, err := op.GetNearestMeta(path)
	if errors.Is(err, errs.MetaNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !common.CanAccess(creator, meta, path, meta.Password) {
		return nil, errs.PermissionDenied
	}
	return meta, nil
}

func ResolvePath(s *model.Sharing, path string) (string, *model.Meta, error) {
	realPath, err := op.GetSharingUnwrapPath(s, path)
	if err != nil {
		return "", nil, err
	}
	meta, err := CheckPath(s.Creator, realPath)
	if err != nil {
		return "", nil, err
	}
	return realPath, meta, nil
}

func List(ctx context.Context, sid, path string, args model.SharingListArgs) (*model.Sharing, []model.Obj, error) {
	sharing, res, err := list(ctx, sid, path, args)
	if err != nil {
		log.Errorf("failed list sharing %s/%s: %+v", sid, path, err)
		return nil, nil, err
	}
	return sharing, res, nil
}

func Get(ctx context.Context, sid, path string, args model.SharingListArgs) (*model.Sharing, model.Obj, error) {
	sharing, res, err := get(ctx, sid, path, args)
	if err != nil {
		log.Warnf("failed get sharing %s/%s: %s", sid, path, err)
		return nil, nil, err
	}
	return sharing, res, nil
}

func ArchiveMeta(ctx context.Context, sid, path string, args model.SharingArchiveMetaArgs) (*model.Sharing, *model.ArchiveMetaProvider, error) {
	sharing, res, err := archiveMeta(ctx, sid, path, args)
	if err != nil {
		log.Warnf("failed get sharing archive meta %s/%s: %s", sid, path, err)
		return nil, nil, err
	}
	return sharing, res, nil
}

func ArchiveList(ctx context.Context, sid, path string, args model.SharingArchiveListArgs) (*model.Sharing, []model.Obj, error) {
	sharing, res, err := archiveList(ctx, sid, path, args)
	if err != nil {
		log.Warnf("failed list sharing archive %s/%s: %s", sid, path, err)
		return nil, nil, err
	}
	return sharing, res, nil
}

type LinkArgs struct {
	model.SharingListArgs
	model.LinkArgs
}

func Link(ctx context.Context, sid, path string, args *LinkArgs) (*model.Sharing, *model.Link, model.Obj, error) {
	sharing, res, file, err := link(ctx, sid, path, args)
	if err != nil {
		log.Errorf("failed get sharing link %s/%s: %+v", sid, path, err)
		return nil, nil, nil, err
	}
	return sharing, res, file, nil
}
