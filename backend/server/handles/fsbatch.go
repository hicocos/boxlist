package handles

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"golang.org/x/text/unicode/norm"
)

type batchDir struct {
	name   string
	parent int
	keep   bool
}

func checkRecursiveRoot(c *gin.Context, dir *fs.BatchDirectory) bool {
	if err := dir.CheckRecursiveRoot(c.Request.Context()); err != nil {
		if errors.Is(err, errs.PermissionDenied) {
			common.ErrorResp(c, err, 403)
		} else {
			common.ErrorResp(c, err, 500)
		}
		return false
	}
	return true
}

// Scan in breadth-first order, so "skip" keeps the first file encountered.
// Empty-folder cleanup can walk the same list backwards, children first.
func scanBatchDirs(c *gin.Context, root string, onFile func(string, model.Obj) bool) ([]batchDir, bool) {
	dirs := []batchDir{{name: root, keep: true}}
	for i := 0; i < len(dirs); i++ {
		dir := dirs[i].name
		if !checkItemAccess(c, dir, common.CanRead, common.CanWrite) {
			return nil, false
		}
		listing, ok := listBatchDirectory(c, dir)
		if !ok || (i == 0 && !checkRecursiveRoot(c, listing)) {
			return nil, false
		}
		if len(listing.Visible) < len(listing.Occupied) {
			dirs[i].keep = true
		}
		links, _ := listing.Storage.(driver.DirectoryLinks)
		for _, file := range listing.Visible {
			file = listing.Occupied[file.GetName()]
			if err := checkRelativePath(file.GetName()); err != nil {
				common.ErrorResp(c, err, 403)
				return nil, false
			}
			if !file.IsDir() {
				dirs[i].keep = true
				if onFile != nil && !onFile(dir, file) {
					return nil, false
				}
				continue
			}
			if links != nil && !model.ObjHasMask(file, model.Virtual) {
				linked, err := links.IsDirectoryLink(file)
				if err != nil {
					common.ErrorResp(c, err, 500)
					return nil, false
				}
				if linked {
					dirs[i].keep = true
					continue
				}
			}
			dirs = append(dirs, batchDir{
				name: path.Join(dir, file.GetName()), parent: i, keep: model.ObjHasMask(file, model.Virtual|model.NoRemove),
			})
		}
	}
	return dirs, true
}

type RecursiveMoveReq struct {
	SrcDir         string `json:"src_dir"`
	DstDir         string `json:"dst_dir"`
	ConflictPolicy string `json:"conflict_policy"`
}

func FsRecursiveMove(c *gin.Context) {
	var req RecursiveMoveReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	switch req.ConflictPolicy {
	case "":
		req.ConflictPolicy = CANCEL
	case CANCEL, SKIP, OVERWRITE:
	default:
		common.ErrorStrResp(c, "invalid conflict policy", 400)
		return
	}

	ctx := c.Request.Context()
	user := ctx.Value(conf.UserKey).(*model.User)
	if !user.CanMove() {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	srcDir, err := user.JoinPath(req.SrcDir)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	dstDir, err := user.JoinPath(req.DstDir)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	if !checkItemAccess(c, dstDir, common.CanWrite) {
		return
	}
	dst, ok := listBatchDirectory(c, dstDir)
	if !ok || !checkRecursiveRoot(c, dst) {
		return
	}

	// Overwriting an existing destination must not discard one of two
	// same-named sources when flattening different subdirectories.
	planned := make(map[string]bool)
	skipped := 0
	var paths []string
	_, ok = scanBatchDirs(c, srcDir, func(dir string, file model.Obj) bool {
		if dir == dstDir {
			return true
		}
		name := file.GetName()
		key := renameKey(name)
		if planned[key] {
			if req.ConflictPolicy == SKIP {
				skipped++
				return true
			}
			common.ErrorStrResp(c, fmt.Sprintf("multiple source files named [%s]", name), 403)
			return false
		}
		target, ok := batchTarget(c, dst, dstDir, name)
		if !ok {
			return false
		}
		if target != nil {
			switch req.ConflictPolicy {
			case SKIP:
				skipped++
				return true
			case CANCEL:
				common.ErrorStrResp(c, fmt.Sprintf("file [%s] exists", name), 403)
				return false
			}
			if target.IsDir() {
				common.ErrorStrResp(c, fmt.Sprintf("file and directory conflict [%s]", name), 409)
				return false
			}
			if model.ObjHasMask(target, model.NoWrite) {
				common.ErrorResp(c, errs.PermissionDenied, 403)
				return false
			}
		}
		if model.ObjHasMask(file, model.NoMove) {
			common.ErrorResp(c, errs.PermissionDenied, 403)
			return false
		}
		src := path.Join(dir, name)
		dest := path.Join(dstDir, name)
		if !checkItemAccess(c, src, common.CanRead, common.CanWrite) ||
			!checkItemAccess(c, dest, common.CanWrite) {
			return false
		}
		if target != nil && !common.CheckAccessResult(c, fs.CheckTransferPaths(src, dest)) {
			return false
		}
		planned[key] = true
		paths = append(paths, src)
		return true
	})
	if !ok {
		return
	}
	runTransfers(c, "Move", paths, dstDir, skipped, fs.Move)
}

type RemoveEmptyDirectoryReq struct {
	SrcDir string `json:"src_dir"`
}

func FsRemoveEmptyDirectory(c *gin.Context) {
	var req RemoveEmptyDirectoryReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	ctx := c.Request.Context()
	user := ctx.Value(conf.UserKey).(*model.User)
	if !user.CanRemove() {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	root, err := user.JoinPath(req.SrcDir)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	dirs, ok := scanBatchDirs(c, root, nil)
	if !ok {
		return
	}
	removed := 0
	for i := len(dirs) - 1; i > 0; i-- {
		dir := dirs[i]
		if dir.keep {
			dirs[dir.parent].keep = true
			continue
		}
		if err := fs.RemoveEmptyDir(ctx, dir.name); err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		removed++
	}
	common.SuccessResp(c, gin.H{"removed": removed})
}

type RenameObject struct {
	SrcName string `json:"src_name"`
	NewName string `json:"new_name"`
}

type BatchRenameReq struct {
	SrcDir        string         `json:"src_dir"`
	RenameObjects []RenameObject `json:"rename_objects"`
}

func FsBatchRename(c *gin.Context) {
	var req BatchRenameReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if len(req.RenameObjects) == 0 {
		common.ErrorStrResp(c, "Empty file names", 400)
		return
	}
	renameBatch(c, req.SrcDir, func([]model.Obj) []RenameObject { return req.RenameObjects })
}

type RegexRenameReq struct {
	SrcDir       string `json:"src_dir"`
	SrcNameRegex string `json:"src_name_regex"`
	NewNameRegex string `json:"new_name_regex"`
}

func FsRegexRename(c *gin.Context) {
	var req RegexRenameReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	re, err := regexp.Compile(req.SrcNameRegex)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	renameBatch(c, req.SrcDir, func(files []model.Obj) []RenameObject {
		var changes []RenameObject
		for _, file := range files {
			name := file.GetName()
			if re.MatchString(name) {
				changes = append(changes, RenameObject{name, re.ReplaceAllString(name, req.NewNameRegex)})
			}
		}
		return changes
	})
}

// Match the preview's conservative conflict check across storage providers.
func renameKey(name string) string {
	return utils.FoldPath(norm.NFC.String(name))
}

func renameBatch(c *gin.Context, dir string, plan func([]model.Obj) []RenameObject) {
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	if !user.CanRename() {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	reqPath, err := user.JoinPath(dir)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	if !checkItemAccess(c, reqPath, common.CanRead, common.CanWrite) {
		return
	}
	ctx := c.Request.Context()
	listing, ok := listBatchDirectory(c, reqPath)
	if !ok {
		return
	}

	// Validate the full plan against the same directory snapshot before any
	// rename. A paginated client may have never seen the conflicting name.
	changes := plan(listing.Visible)
	existing := make(map[string]model.Obj, len(listing.Visible))
	occupied := make(map[string]int, len(listing.Occupied))
	for _, file := range listing.Visible {
		existing[file.GetName()] = listing.Occupied[file.GetName()]
	}
	for name := range listing.Occupied {
		occupied[renameKey(name)]++
	}
	targets := make(map[string]bool, len(changes))
	for _, change := range changes {
		src, dst := change.SrcName, change.NewName
		if checkRelativePath(src) != nil || checkRelativePath(dst) != nil || strings.TrimSpace(dst) == "" {
			common.ErrorResp(c, errs.RelativePath, 403)
			return
		}
		file, ok := existing[src]
		if !ok {
			common.ErrorStrResp(c, fmt.Sprintf("missing or repeated source [%s]", src), 409)
			return
		}
		delete(existing, src)
		if src == dst {
			continue
		}
		if model.ObjHasMask(file, model.NoRename|model.Virtual) {
			common.ErrorResp(c, errs.PermissionDenied, 403)
			return
		}
		key := renameKey(dst)
		if targets[key] || occupied[key] > 1 || (occupied[key] == 1 && key != renameKey(src)) {
			common.ErrorStrResp(c, fmt.Sprintf("file [%s] exists or is targeted twice", dst), 409)
			return
		}
		targets[key] = true
		if !checkTreeAccess(c, path.Join(reqPath, src), common.CanRead, common.CanWrite) ||
			!checkTreeAccess(c, path.Join(reqPath, dst), common.CanWrite) {
			return
		}
		if obj, ok := batchTarget(c, listing, reqPath, dst); !ok {
			return
		} else if obj != nil && obj.GetName() != src {
			common.ErrorStrResp(c, fmt.Sprintf("file [%s] exists", dst), 409)
			return
		}
	}
	for _, change := range changes {
		if change.SrcName == change.NewName {
			continue
		}
		if err := fs.Rename(ctx, path.Join(reqPath, change.SrcName), change.NewName); err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
	}
	common.SuccessResp(c)
}
