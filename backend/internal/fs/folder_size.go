package fs

import (
	"cmp"
	"path"
	"slices"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	log "github.com/sirupsen/logrus"
)

func applyFolderSizes(storage driver.Driver, user *model.User, parent string, objs, virtualFiles []model.Obj) {
	sizer, ok := storage.(driver.FolderSizer)
	if !ok {
		return
	}
	lookup := sizer.CachedFolderSizes()
	if lookup == nil {
		return
	}
	metas, err := op.GetMetaSnapshot()
	if err != nil {
		log.Warnf("S3 folder sizes: read metadata rules: %v", err)
		return
	}

	nestedMounts := make(map[string]struct{}, len(virtualFiles))
	for _, obj := range virtualFiles {
		nestedMounts[obj.GetName()] = struct{}{}
	}
	hasSizes := false
	for i, obj := range objs {
		if !obj.IsDir() || obj.GetPath() == "" {
			continue
		}
		if _, exists := nestedMounts[obj.GetName()]; exists {
			continue
		}
		size, ok := lookup(obj.GetPath())
		if ok && canShowFolderSize(user, path.Join(parent, obj.GetName()), metas) {
			objs[i] = &model.ObjFolderSize{Obj: obj, Size: size}
			hasSizes = true
		}
	}
	cfg := storage.GetStorage()
	if hasSizes && cfg.OrderBy == "size" {
		slices.SortStableFunc(objs, func(a, b model.Obj) int {
			if cfg.OrderDirection == "desc" {
				a, b = b, a
			}
			return cmp.Compare(a.GetSize(), b.GetSize())
		})
		model.ExtractFolder(objs, cfg.ExtractFolder)
	}
}

// Aggregates include every object under a prefix. Withhold them if the
// subtree may contain objects hidden from this user.
func canShowFolderSize(user *model.User, folder string, metas []model.Meta) bool {
	for _, meta := range metas {
		descendant := common.MetaCoversPath(folder, meta.Path, true)
		if len(meta.ReadUsers) != 0 && !slices.Contains(meta.ReadUsers, user.ID) &&
			(descendant || common.MetaCoversPath(meta.Path, folder, meta.ReadUsersSub)) {
			return false
		}
		if meta.Password != "" && !user.CanAccessWithoutPassword() &&
			(descendant || common.MetaCoversPath(meta.Path, folder, meta.PSub)) {
			return false
		}
		if meta.Hide != "" && !user.CanSeeHides() &&
			(descendant || common.MetaCoversPath(meta.Path, folder, meta.HSub)) {
			return false
		}
	}
	return true
}
