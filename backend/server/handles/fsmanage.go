package handles

import (
	"context"
	"fmt"
	stdpath "path"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/sign"
	"github.com/OpenListTeam/OpenList/v4/internal/task"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

type MkdirOrLinkReq struct {
	Path string `json:"path" form:"path"`
}

func FsMkdir(c *gin.Context) {
	var req MkdirOrLinkReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	reqPath, err := user.JoinPath(req.Path)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	if !common.CheckContentWrite(c, user, reqPath) {
		return
	}
	if err := fs.MakeDir(c.Request.Context(), reqPath); err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c)
}

type transferReq struct {
	SrcDir    string   `json:"src_dir"`
	DstDir    string   `json:"dst_dir"`
	Names     []string `json:"names"`
	Overwrite bool     `json:"overwrite"`
	// The public copy and move APIs use different names for merging folders.
	Merge        bool `json:"merge"`
	SkipExisting bool `json:"skip_existing"`
}

func FsMove(c *gin.Context) { transferFiles(c, true) }
func FsCopy(c *gin.Context) { transferFiles(c, false) }

// Only a confirmed missing object is a free name. A storage error must
// never silently turn a no-overwrite operation into an overwrite.
func lookupTarget(c *gin.Context, path string) (model.Obj, bool) {
	obj, err := fs.Get(c.Request.Context(), path, &fs.GetArgs{NoLog: true})
	if err != nil && !errs.IsObjectNotFound(err) {
		common.ErrorResp(c, err, 500)
		return nil, false
	}
	return obj, true
}

func batchTarget(c *gin.Context, d *fs.BatchDirectory, dir, name string) (model.Obj, bool) {
	if d != nil {
		if obj, ok := d.Occupied[name]; ok {
			return obj, true
		}
		// A local listing can omit hidden files that the driver can still replace.
		if d.Storage == nil || !d.Storage.Config().NoCache {
			return nil, true
		}
	}
	return lookupTarget(c, stdpath.Join(dir, name))
}

// A selected file or folder may have a more specific rule than its parent.
func checkItemAccess(c *gin.Context, path string, checks ...common.AccessCheck) bool {
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	meta, err := op.GetNearestMeta(path)
	if err != nil && !errors.Is(err, errs.MetaNotFound) {
		common.ErrorResp(c, err, 500, true)
		return false
	}
	for _, check := range checks {
		if !check(user, meta, path) {
			common.ErrorResp(c, errs.PermissionDenied, 403)
			return false
		}
	}
	return true
}

func checkTreeAccess(c *gin.Context, path string, checks ...common.AccessCheck) bool {
	if !checkItemAccess(c, path, checks...) {
		return false
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	return common.CheckAccessResult(c, common.CheckDescendantAccess(user, path, checks...))
}

func listBatchDirectory(c *gin.Context, dir string) (*fs.BatchDirectory, bool) {
	meta, err := op.GetNearestMeta(dir)
	if err != nil && !errors.Is(err, errs.MetaNotFound) {
		common.ErrorResp(c, err, 500, true)
		return nil, false
	}
	d, err := fs.ListForBatch(context.WithValue(c.Request.Context(), conf.MetaKey, meta), dir)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return nil, false
	}
	return d, true
}

func transferFiles(c *gin.Context, move bool) {
	var req transferReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if len(req.Names) == 0 {
		common.ErrorStrResp(c, "Empty file names", 400)
		return
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	if (move && !user.CanMove()) || (!move && !user.CanCopy()) {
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
	if srcDir == dstDir {
		common.ErrorStrResp(c, "source and destination directories are the same", 400)
		return
	}
	checks := []common.AccessCheck{common.CanRead}
	action, mask := "Copy", model.NoCopy
	transfer, skip := fs.Copy, req.Merge && !req.Overwrite
	if move {
		action, mask = "Move", model.NoMove
		checks = append(checks, common.CanWrite)
		transfer, skip = fs.Move, req.SkipExisting && !req.Overwrite
		if skip {
			transfer = fs.MoveMerge
		}
	} else if skip {
		transfer = fs.Merge
	}
	if !checkItemAccess(c, srcDir, checks...) || !checkItemAccess(c, dstDir, common.CanWrite) {
		return
	}

	paths, skipped, ok := req.plan(c, srcDir, dstDir, checks, mask, skip)
	if !ok {
		return
	}
	runTransfers(c, action, paths, dstDir, skipped, transfer)
}

func (req *transferReq) plan(c *gin.Context, srcDir, dstDir string, checks []common.AccessCheck, mask model.ObjMask, skip bool) ([]string, int, bool) {
	for _, name := range req.Names {
		if err := checkRelativePath(name); err != nil {
			common.ErrorResp(c, err, 403)
			return nil, 0, false
		}
		srcPath := stdpath.Join(srcDir, name)
		if utils.IsSubPath(srcPath, dstDir) {
			common.ErrorStrResp(c, "destination is inside the source", 400)
			return nil, 0, false
		}
	}
	// Resolve an entire batch against fresh directory listings. Single-item
	// operations retain the driver's direct lookup for large remote folders.
	var sources map[string]model.Obj
	var dst *fs.BatchDirectory
	if len(req.Names) > 1 {
		src, ok := listBatchDirectory(c, srcDir)
		if !ok {
			return nil, 0, false
		}
		sources = make(map[string]model.Obj, len(src.Visible))
		for _, obj := range src.Visible {
			sources[obj.GetName()] = src.Occupied[obj.GetName()]
		}
		dst, ok = listBatchDirectory(c, dstDir)
		if !ok {
			return nil, 0, false
		}
	}
	paths := make([]string, 0, len(req.Names))
	seen := make(map[string]bool, len(req.Names))
	for _, name := range req.Names {
		if seen[name] {
			continue
		}
		seen[name] = true
		srcPath := stdpath.Join(srcDir, name)
		if !checkTreeAccess(c, srcPath, checks...) {
			return nil, 0, false
		}
		src := sources[name]
		if sources == nil {
			var ok bool
			src, ok = lookupTarget(c, srcPath)
			if !ok {
				return nil, 0, false
			}
		}
		if src == nil {
			common.ErrorStrResp(c, fmt.Sprintf("source [%s] no longer exists", name), 409)
			return nil, 0, false
		}
		if model.ObjHasMask(src, mask) {
			common.ErrorResp(c, errs.PermissionDenied, 403)
			return nil, 0, false
		}
		target, ok := batchTarget(c, dst, dstDir, name)
		if !ok {
			return nil, 0, false
		}
		if target != nil {
			if !req.Overwrite {
				if !skip {
					common.ErrorStrResp(c, fmt.Sprintf("file [%s] exists", name), 403)
					return nil, 0, false
				}
				if !target.IsDir() || !src.IsDir() {
					continue
				}
			}
			if target.IsDir() != src.IsDir() {
				common.ErrorStrResp(c, fmt.Sprintf("file and directory conflict [%s]", name), 409)
				return nil, 0, false
			}
			if model.ObjHasMask(target, model.Virtual|model.NoWrite) {
				common.ErrorResp(c, errs.PermissionDenied, 403)
				return nil, 0, false
			}
		}
		dstPath := stdpath.Join(dstDir, name)
		if !checkTreeAccess(c, dstPath, common.CanWrite) {
			return nil, 0, false
		}
		if (src.IsDir() || target != nil) && !common.CheckAccessResult(c, fs.CheckTransferPaths(srcPath, dstPath)) {
			return nil, 0, false
		}
		paths = append(paths, srcPath)
	}
	return paths, len(seen) - len(paths), true
}

type transferFunc func(context.Context, string, string, ...bool) (task.TaskExtensionInfo, error)

func runTransfers(c *gin.Context, action string, paths []string, dstDir string, skipped int, transfer transferFunc) {
	var addedTasks []task.TaskExtensionInfo
	for i, p := range paths {
		t, err := transfer(c.Request.Context(), p, dstDir, i+1 < len(paths))
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		if t != nil {
			addedTasks = append(addedTasks, t)
		}
	}
	result := gin.H{
		"completed": len(paths) - len(addedTasks),
		"skipped":   skipped,
		"message":   action + " operations completed immediately",
	}
	if len(addedTasks) > 0 {
		result["message"] = fmt.Sprintf("Successfully created %d %s task(s)", len(addedTasks), strings.ToLower(action))
		result["tasks"] = getTaskInfos(addedTasks)
	}
	common.SuccessResp(c, result)
}

type RenameReq struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Overwrite bool   `json:"overwrite"`
}

func FsRename(c *gin.Context) {
	var req RenameReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	if !user.CanRename() {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	reqPath, err := user.JoinPath(req.Path)
	if err == nil {
		err = checkRelativePath(req.Name)
	}
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	parentPath := stdpath.Dir(reqPath)
	dstPath := stdpath.Join(parentPath, req.Name)
	if !checkItemAccess(c, parentPath, common.CanWrite) ||
		!checkTreeAccess(c, reqPath, common.CanRead, common.CanWrite) ||
		!checkTreeAccess(c, dstPath, common.CanWrite) {
		return
	}
	if dstPath != reqPath {
		target, ok := lookupTarget(c, dstPath)
		if !ok {
			return
		}
		if target != nil && (!req.Overwrite || model.ObjHasMask(target, model.Virtual|model.NoWrite)) {
			common.ErrorStrResp(c, fmt.Sprintf("file [%s] exists", req.Name), 403)
			return
		}
	}
	if err := fs.Rename(c.Request.Context(), reqPath, req.Name); err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c)
}

func checkRelativePath(path string) error {
	if strings.ContainsAny(path, "/\\\x00") || path == "" || path == "." || path == ".." {
		return errs.RelativePath
	}
	return nil
}

type RemoveReq struct {
	AsTask bool     `json:"as_task"`
	Dir    string   `json:"dir"`
	Names  []string `json:"names"`
}

func FsRemove(c *gin.Context) {
	var req RemoveReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if len(req.Names) == 0 {
		common.ErrorStrResp(c, "Empty file names", 400)
		return
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	if !user.CanRemove() {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	reqPath, err := user.JoinPath(req.Dir)
	if err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	meta, err := op.GetNearestMeta(reqPath)
	if err != nil && !errors.Is(errors.Cause(err), errs.MetaNotFound) {
		common.ErrorResp(c, err, 500, true)
		return
	}
	if !common.CanWrite(user, meta, reqPath) {
		common.ErrorResp(c, errs.PermissionDenied, 403)
		return
	}
	seen := make(map[string]bool, len(req.Names))
	names := req.Names[:0]
	for _, name := range req.Names {
		if err := checkRelativePath(name); err != nil {
			common.ErrorResp(c, err, 403)
			return
		}
		if !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	if req.AsTask {
		t, err := fs.RemoveAsTask(c.Request.Context(), req.Dir, reqPath, names)
		if err != nil {
			common.ErrorResp(c, err, 403)
			return
		}
		common.SuccessResp(c, getTaskInfo(t))
		return
	}
	// Existing API clients expect success only after deletion is complete.
	if err := fs.CheckRemoveTargets(user, reqPath, names); err != nil {
		common.ErrorResp(c, err, 403)
		return
	}
	for _, name := range names {
		if err := fs.Remove(c.Request.Context(), stdpath.Join(reqPath, name)); err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
	}
	common.SuccessResp(c)
}

// Link return real link, just for proxy program, it may contain cookie, so just allowed for admin
func Link(c *gin.Context) {
	var req MkdirOrLinkReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	//user := c.Request.Context().Value(conf.UserKey).(*model.User)
	//rawPath := stdpath.Join(user.BasePath, req.Path)
	// why need not join base_path? because it's always the full path
	rawPath := req.Path
	storage, err := fs.GetStorage(rawPath, &fs.GetStoragesArgs{})
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	if storage.Config().NoLinkURL {
		common.SuccessResp(c, model.Link{
			URL: fmt.Sprintf("%s/p%s?d&sign=%s",
				common.GetApiUrl(c),
				utils.EncodePath(rawPath, true),
				sign.Sign(rawPath)),
		})
		return
	}
	link, _, err := fs.Link(c.Request.Context(), rawPath, model.LinkArgs{IP: c.ClientIP(), Header: c.Request.Header, Redirect: true})
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	defer link.Close()
	common.SuccessResp(c, link)
}
