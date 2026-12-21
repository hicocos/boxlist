package common

import (
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/dlclark/regexp2"
	"github.com/gin-gonic/gin"
)

func IsStorageSignEnabled(rawPath string) bool {
	storage := op.GetBalancedStorage(rawPath)
	return storage != nil && storage.GetStorage().EnableSign
}

func CanRead(user *model.User, meta *model.Meta, path string) bool {
	// nil user is treated as internal/system context and bypasses per-user read restrictions
	if user == nil {
		return true
	}
	if meta != nil && len(meta.ReadUsers) > 0 && !slices.Contains(meta.ReadUsers, user.ID) && MetaCoversPath(meta.Path, path, meta.ReadUsersSub) {
		return false
	}
	return true
}

func CanWrite(user *model.User, meta *model.Meta, path string) bool {
	// nil user is treated as internal/system context and bypasses per-user write restrictions
	if user == nil {
		return true
	}
	if meta != nil && len(meta.WriteUsers) > 0 && !slices.Contains(meta.WriteUsers, user.ID) && MetaCoversPath(meta.Path, path, meta.WriteUsersSub) {
		return false
	}
	return true
}

func CanWriteContentBypassUserPerms(meta *model.Meta, path string) bool {
	if meta == nil || !meta.Write {
		return false
	}
	if utils.PathEqual(meta.Path, path) {
		return true
	}
	return utils.IsSubPath(meta.Path, path) && meta.WSub
}

type AccessCheck func(*model.User, *model.Meta, string) bool

func CheckDescendantAccess(user *model.User, root string, checks ...AccessCheck) error {
	rules, err := op.GetRestrictedDescendants(root)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		for _, check := range checks {
			if !check(user, rule, rule.Path) {
				return errs.PermissionDenied
			}
		}
	}
	return nil
}

func CheckContentWrite(c *gin.Context, user *model.User, target string) bool {
	return CheckAccessResult(c, CheckWritePath(user, target, true))
}

func CheckAccessResult(c *gin.Context, err error) bool {
	if err != nil {
		if errors.Is(err, errs.PermissionDenied) {
			ErrorResp(c, err, 403)
		} else {
			ErrorResp(c, err, 500, true)
		}
		return false
	}
	return true
}

// An individual target may be read-only even when its parent is writable.
// Upload and mkdir also need the content permission. Move, copy and delete
// have their own permissions.
func CheckWritePath(user *model.User, target string, requireContent bool) error {
	parent := path.Dir(target)
	meta, err := op.GetNearestMeta(parent)
	if err != nil && !errors.Is(err, errs.MetaNotFound) {
		return err
	}
	if requireContent && !user.CanWriteContent() && !CanWriteContentBypassUserPerms(meta, parent) {
		return errs.PermissionDenied
	}
	if !CanWrite(user, meta, parent) {
		return errs.PermissionDenied
	}
	meta, err = op.GetNearestMeta(target)
	if err != nil && !errors.Is(err, errs.MetaNotFound) {
		return err
	}
	if !CanWrite(user, meta, target) {
		return errs.PermissionDenied
	}
	if !requireContent {
		return CheckDescendantAccess(user, target, CanWrite)
	}
	return nil
}

func CanAccess(user *model.User, meta *model.Meta, reqPath string, password string) bool {
	return canAccess(user, meta, reqPath, password, nil)
}

// NewAccessFilter reuses compiled hide rules for the duration of one scan.
// Decisions still depend on the exact file path, user and password.
func NewAccessFilter(user *model.User, password string) func(*model.Meta, string) bool {
	patterns := make(map[string]*regexp2.Regexp)
	return func(meta *model.Meta, reqPath string) bool {
		return canAccess(user, meta, reqPath, password, patterns)
	}
}

func canAccess(user *model.User, meta *model.Meta, reqPath string, password string, patterns map[string]*regexp2.Regexp) bool {
	// if the reqPath is in hide (only can check the nearest meta) and user can't see hides, can't access
	if meta != nil && !user.CanSeeHides() && meta.Hide != "" &&
		MetaCoversPath(meta.Path, path.Dir(reqPath), meta.HSub) { // the meta should apply to the parent of current path
		for hide := range strings.SplitSeq(meta.Hide, "\n") {
			re := patterns[hide]
			if re == nil {
				re = regexp2.MustCompile(hide, regexp2.None)
				if patterns != nil {
					patterns[hide] = re
				}
			}
			if isMatch, _ := re.MatchString(path.Base(reqPath)); isMatch {
				return false
			}
		}
	}
	if !CanRead(user, meta, reqPath) {
		return false
	}
	// if is not guest and can access without password
	if user.CanAccessWithoutPassword() {
		return true
	}
	// if meta is nil or password is empty, can access
	if meta == nil || meta.Password == "" {
		return true
	}
	// if meta doesn't apply to sub_folder, can access
	if !MetaCoversPath(meta.Path, reqPath, meta.PSub) {
		return true
	}
	// validate password
	return meta.Password == password
}

func MetaCoversPath(metaPath, reqPath string, applyToSubFolder bool) bool {
	metaPath = utils.FixAndCleanPath(metaPath)
	reqPath = utils.FixAndCleanPath(reqPath)
	if strings.EqualFold(metaPath, reqPath) {
		return true
	}
	if !applyToSubFolder {
		return false
	}
	for reqPath != "/" {
		reqPath = path.Dir(reqPath)
		if strings.EqualFold(metaPath, reqPath) {
			return true
		}
	}
	return false
}

// ShouldProxy TODO need optimize
// when should be proxy?
// 1. config.MustProxy()
// 2. storage.WebProxy
// 3. proxy_types
func ShouldProxy(storage driver.Driver, filename string) bool {
	if storage.Config().MustProxy() || storage.GetStorage().WebProxy {
		return true
	}
	if utils.SliceContains(conf.SlicesMap[conf.ProxyTypes], utils.Ext(filename)) {
		return true
	}
	return false
}
