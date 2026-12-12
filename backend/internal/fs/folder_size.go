package fs

import (
	"path"
	"slices"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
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
	canShow := folderSizeVisibility(user, metas)
	hasSizes := false
	for i, obj := range objs {
		if !obj.IsDir() || obj.GetPath() == "" {
			continue
		}
		if _, exists := nestedMounts[obj.GetName()]; exists {
			continue
		}
		size, ok := lookup(obj.GetPath())
		if ok && canShow(path.Join(parent, obj.GetName())) {
			objs[i] = &model.ObjFolderSize{Obj: obj, Size: size}
			hasSizes = true
		}
	}
	cfg := storage.GetStorage()
	if hasSizes && cfg.OrderBy == "size" {
		model.SortFiles(objs, cfg.OrderBy, cfg.OrderDirection)
		model.ExtractFolder(objs, cfg.ExtractFolder)
	}
}

// A restricted item makes every ancestor's aggregate private. The value in
// blocked records whether the restriction also applies to every descendant.
func folderSizeVisibility(user *model.User, metas []model.Meta) func(string) bool {
	blocked := make(map[string]bool)
	for _, meta := range metas {
		read := len(meta.ReadUsers) != 0 && !slices.Contains(meta.ReadUsers, user.ID)
		password := meta.Password != "" && !user.CanAccessWithoutPassword()
		hide := meta.Hide != "" && !user.CanSeeHides()
		if !read && !password && !hide {
			continue
		}
		p := utils.FoldPath(utils.FixAndCleanPath(meta.Path))
		blocked[p] = blocked[p] || (read && meta.ReadUsersSub) || (password && meta.PSub) || (hide && meta.HSub)
		for p != "/" {
			p = path.Dir(p)
			if _, seen := blocked[p]; seen {
				break
			}
			blocked[p] = false
		}
	}
	return func(folder string) bool {
		if len(blocked) == 0 {
			return true
		}
		p := utils.FoldPath(utils.FixAndCleanPath(folder))
		if _, found := blocked[p]; found {
			return false
		}
		for p != "/" {
			p = path.Dir(p)
			if blocked[p] {
				return false
			}
		}
		return true
	}
}
