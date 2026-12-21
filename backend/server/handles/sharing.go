package handles

import (
	"io"
	neturl "net/url"
	stdpath "path"
	"regexp"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/internal/sharing"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

func sharingURL(c *gin.Context, s *model.Sharing, endpoint, path string, query neturl.Values) string {
	url := common.GetApiUrl(c) + endpoint + utils.EncodePath("/"+s.ID+"/"+strings.TrimLeft(path, "/"), true)
	if s.Pwd != "" {
		query.Set("pwd", s.Pwd)
	}
	if len(query) > 0 {
		url += "?" + query.Encode()
	}
	return url
}

// Keep third-party thumbnails intact. Local thumbnails must go through the
// share's current permissions, code and visit limit just like the full file.
func sharingThumbnail(c *gin.Context, s *model.Sharing, path string, obj model.Obj, single bool) string {
	thumb, _ := model.GetThumb(obj)
	if thumb == "" || !strings.HasPrefix(thumb, common.GetApiUrl(c)+"/d/") {
		return thumb
	}
	if !single {
		path = stdpath.Join(path, obj.GetName())
	}
	return sharingURL(c, s, "/sd", path, neturl.Values{"type": {"thumb"}})
}

func SharingGet(c *gin.Context, req *FsGetReq) {
	sid, path, _ := strings.Cut(strings.TrimPrefix(req.Path, "/"), "/")
	if sid == "" {
		common.ErrorStrResp(c, "invalid share id", 400)
		return
	}
	s, obj, err := sharing.Get(c.Request.Context(), sid, path, model.SharingListArgs{
		Refresh:   false,
		Pwd:       req.Password,
		VisitorIP: c.ClientIP(),
	})
	if dealError(c, err) {
		return
	}
	if req.audioMetadata {
		realPath, err := op.GetSharingUnwrapPath(s, path)
		if dealError(c, err) {
			return
		}
		common.SuccessResp(c, audioMetadataFor(c, realPath, obj))
		return
	}
	if dealError(c, op.CountSharingAccess(s, c.ClientIP())) {
		return
	}
	url := ""
	if !obj.IsDir() {
		url = sharingURL(c, s, "/sd", path, neturl.Values{})
	}
	thumb := sharingThumbnail(c, s, path, obj, true)
	views := sharingDerivativeViews(c, s, path, []model.Obj{obj}, req.Password, true)
	common.SuccessResp(c, FsGetResp{
		ObjResp: ObjResp{
			Name:        obj.GetName(),
			Size:        obj.GetSize(),
			IsDir:       obj.IsDir(),
			Modified:    obj.ModTime(),
			Created:     obj.CreateTime(),
			HashInfoStr: obj.GetHash().String(),
			HashInfo:    obj.GetHash().Export(),
			Sign:        "",
			Type:        utils.GetObjType(obj.GetName(), obj.IsDir()),
			Thumb:       thumb,
			Derivatives: views[obj.GetName()],
		},
		RawURL:   url,
		Readme:   s.Readme,
		Header:   s.Header,
		Provider: "unknown",
		Related:  nil,
	})
}

func SharingList(c *gin.Context, req *ListReq) {
	sid, path, _ := strings.Cut(strings.TrimPrefix(req.Path, "/"), "/")
	if sid == "" {
		common.ErrorStrResp(c, "invalid share id", 400)
		return
	}
	s, objs, err := sharing.List(c.Request.Context(), sid, path, model.SharingListArgs{
		Refresh:   req.Refresh,
		Pwd:       req.Password,
		VisitorIP: c.ClientIP(),
	})
	if dealError(c, err) {
		return
	}
	if dealError(c, op.CountSharingAccess(s, c.ClientIP())) {
		return
	}
	total, objs := pagination(objs, &req.PageReq)
	views := sharingDerivativeViews(c, s, path, objs, req.Password, false)
	content := utils.MustSliceConvert(objs, func(obj model.Obj) ObjResp {
		thumb := sharingThumbnail(c, s, path, obj, false)
		return ObjResp{
			Name:        obj.GetName(),
			Size:        obj.GetSize(),
			IsDir:       obj.IsDir(),
			Modified:    obj.ModTime(),
			Created:     obj.CreateTime(),
			HashInfoStr: obj.GetHash().String(),
			HashInfo:    obj.GetHash().Export(),
			Sign:        "",
			Thumb:       thumb,
			Derivatives: views[obj.GetName()],
			Type:        utils.GetObjType(obj.GetName(), obj.IsDir()),
		}
	})
	attachCachedAudioMetadata(c, content, objs, func(name string) string {
		realPath, _ := op.GetSharingUnwrapPath(s, stdpath.Join(path, name))
		return realPath
	}, func(string) bool { return true })
	common.SuccessResp(c, FsListResp{
		Content:  content,
		Total:    int64(total),
		Readme:   s.Readme,
		Header:   s.Header,
		Write:    false,
		Provider: "unknown",
	})
}

func SharingArchiveMeta(c *gin.Context, req *ArchiveMetaReq) {
	if !setting.GetBool(conf.ShareArchivePreview) {
		common.ErrorStrResp(c, "sharing archives previewing is not allowed", 403)
		return
	}
	sid, path, _ := strings.Cut(strings.TrimPrefix(req.Path, "/"), "/")
	if sid == "" {
		common.ErrorStrResp(c, "invalid share id", 400)
		return
	}
	archiveArgs := model.ArchiveArgs{
		LinkArgs: model.LinkArgs{
			Header: c.Request.Header,
			Type:   c.Query("type"),
		},
		Password: req.ArchivePass,
	}
	s, ret, err := sharing.ArchiveMeta(c.Request.Context(), sid, path, model.SharingArchiveMetaArgs{
		ArchiveMetaArgs: model.ArchiveMetaArgs{
			ArchiveArgs: archiveArgs,
			Refresh:     req.Refresh,
		},
		Pwd:       req.Password,
		VisitorIP: c.ClientIP(),
	})
	if dealError(c, err) {
		return
	}
	if dealError(c, op.CountSharingAccess(s, c.ClientIP())) {
		return
	}
	url := sharingURL(c, s, "/sad", path, neturl.Values{})
	common.SuccessResp(c, ArchiveMetaResp{
		Comment:     ret.GetComment(),
		IsEncrypted: ret.IsEncrypted(),
		Content:     toContentResp(ret.GetTree()),
		Sort:        ret.Sort,
		RawURL:      url,
		Sign:        "",
	})
}

func SharingArchiveList(c *gin.Context, req *ArchiveListReq) {
	if !setting.GetBool(conf.ShareArchivePreview) {
		common.ErrorStrResp(c, "sharing archives previewing is not allowed", 403)
		return
	}
	sid, path, _ := strings.Cut(strings.TrimPrefix(req.Path, "/"), "/")
	if sid == "" {
		common.ErrorStrResp(c, "invalid share id", 400)
		return
	}
	innerArgs := model.ArchiveInnerArgs{
		ArchiveArgs: model.ArchiveArgs{
			LinkArgs: model.LinkArgs{
				Header: c.Request.Header,
				Type:   c.Query("type"),
			},
			Password: req.ArchivePass,
		},
		InnerPath: utils.FixAndCleanPath(req.InnerPath),
	}
	s, objs, err := sharing.ArchiveList(c.Request.Context(), sid, path, model.SharingArchiveListArgs{
		ArchiveListArgs: model.ArchiveListArgs{
			ArchiveInnerArgs: innerArgs,
			Refresh:          req.Refresh,
		},
		Pwd:       req.Password,
		VisitorIP: c.ClientIP(),
	})
	if dealError(c, err) {
		return
	}
	if dealError(c, op.CountSharingAccess(s, c.ClientIP())) {
		return
	}
	total, objs := pagination(objs, &req.PageReq)
	ret, _ := utils.SliceConvert(objs, func(src model.Obj) (ObjResp, error) {
		return toObjsRespWithoutSignAndThumb(src), nil
	})
	common.SuccessResp(c, common.PageResp{
		Content: ret,
		Total:   int64(total),
	})
}

func SharingDown(c *gin.Context) {
	sid := c.Request.Context().Value(conf.SharingIDKey).(string)
	path := c.Request.Context().Value(conf.PathKey).(string)
	path = utils.FixAndCleanPath(path)
	pwd := c.Query("pwd")
	s, err := op.GetSharingById(sid)
	if err == nil {
		if !op.SharingValidFor(s, c.ClientIP()) {
			err = errs.InvalidSharing
		} else if !s.Verify(pwd) {
			err = errs.WrongShareCode
		} else if len(s.Files) != 1 && path == "/" {
			err = errors.New("cannot get sharing root link")
		}
	}
	if dealErrorPage(c, err) {
		return
	}
	unwrapPath, _, err := sharing.ResolvePath(s, path)
	if dealErrorPage(c, err) {
		return
	}
	storage, actualPath, err := op.GetStorageAndActualPath(unwrapPath)
	if dealErrorPage(c, err) {
		return
	}
	if setting.GetBool(conf.ShareForceProxy) || common.ShouldProxy(storage, stdpath.Base(actualPath)) {
		if _, ok := c.GetQuery("d"); !ok {
			if url := common.GenerateDownProxyURL(storage.GetStorage(), unwrapPath); url != "" {
				if allowSharingDownload(c, s, nil) {
					c.Redirect(302, url)
				}
				return
			}
		}
		link, obj, err := op.Link(c.Request.Context(), storage, actualPath, model.LinkArgs{
			Header: c.Request.Header,
			Type:   c.Query("type"),
		})
		if err != nil {
			common.ErrorPage(c, errors.WithMessage(err, "failed get sharing link"), 500)
			return
		}
		if allowSharingDownload(c, s, link) {
			proxy(c, link, obj, storage.GetStorage().ProxyRange)
		}
	} else {
		link, _, err := op.Link(c.Request.Context(), storage, actualPath, model.LinkArgs{
			IP:       c.ClientIP(),
			Header:   c.Request.Header,
			Type:     c.Query("type"),
			Redirect: true,
		})
		if err != nil {
			common.ErrorPage(c, errors.WithMessage(err, "failed get sharing link"), 500)
			return
		}
		if allowSharingDownload(c, s, link) {
			redirect(c, link)
		}
	}
}

func SharingArchiveExtract(c *gin.Context) {
	if !setting.GetBool(conf.ShareArchivePreview) {
		common.ErrorPage(c, errors.New("sharing archives previewing is not allowed"), 403)
		return
	}
	sid := c.Request.Context().Value(conf.SharingIDKey).(string)
	path := c.Request.Context().Value(conf.PathKey).(string)
	path = utils.FixAndCleanPath(path)
	pwd := c.Query("pwd")
	innerPath := utils.FixAndCleanPath(c.Query("inner"))
	archivePass := c.Query("pass")
	s, err := op.GetSharingById(sid)
	if err == nil {
		if !op.SharingValidFor(s, c.ClientIP()) {
			err = errs.InvalidSharing
		} else if !s.Verify(pwd) {
			err = errs.WrongShareCode
		} else if len(s.Files) != 1 && path == "/" {
			err = errors.New("cannot extract sharing root")
		}
	}
	if dealErrorPage(c, err) {
		return
	}
	unwrapPath, _, err := sharing.ResolvePath(s, path)
	if dealErrorPage(c, err) {
		return
	}
	storage, actualPath, err := op.GetStorageAndActualPath(unwrapPath)
	if dealErrorPage(c, err) {
		return
	}
	args := model.ArchiveInnerArgs{
		ArchiveArgs: model.ArchiveArgs{
			LinkArgs: model.LinkArgs{
				Header: c.Request.Header,
				Type:   c.Query("type"),
			},
			Password: archivePass,
		},
		InnerPath: innerPath,
	}
	if _, ok := storage.(driver.ArchiveReader); ok {
		if setting.GetBool(conf.ShareForceProxy) || common.ShouldProxy(storage, stdpath.Base(actualPath)) {
			link, obj, err := op.DriverExtract(c.Request.Context(), storage, actualPath, args)
			if dealErrorPage(c, err) {
				return
			}
			if allowSharingDownload(c, s, link) {
				proxy(c, link, obj, storage.GetStorage().ProxyRange)
			}
		} else {
			args.Redirect = true
			link, _, err := op.DriverExtract(c.Request.Context(), storage, actualPath, args)
			if dealErrorPage(c, err) {
				return
			}
			if allowSharingDownload(c, s, link) {
				redirect(c, link)
			}
		}
	} else {
		rc, size, err := op.InternalExtract(c.Request.Context(), storage, actualPath, args)
		if dealErrorPage(c, err) {
			return
		}
		fileName := stdpath.Base(innerPath)
		if allowSharingDownload(c, s, rc) {
			proxyInternalExtract(c, rc, size, fileName)
		}
	}
}

// Only charge a successful lookup. If another visitor claimed the last
// visit in the meantime, close the resource before sending any bytes.
func allowSharingDownload(c *gin.Context, s *model.Sharing, resource io.Closer) bool {
	if err := op.CountSharingAccess(s, c.ClientIP()); err != nil {
		if resource != nil {
			_ = resource.Close()
		}
		dealErrorPage(c, err)
		return false
	}
	return true
}

func dealError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	} else if errors.Is(err, errs.SharingNotFound) {
		common.ErrorStrResp(c, "the share does not exist", 500)
	} else if errors.Is(err, errs.InvalidSharing) {
		common.ErrorStrResp(c, "the share has expired or is no longer valid", 500)
	} else if errors.Is(err, errs.WrongShareCode) || errors.Is(err, errs.PermissionDenied) {
		common.ErrorResp(c, err, 403)
	} else if errors.Is(err, errs.WrongArchivePassword) {
		common.ErrorResp(c, err, 202)
	} else {
		common.ErrorResp(c, err, 500)
	}
	return true
}

func dealErrorPage(c *gin.Context, err error) bool {
	if err == nil {
		return false
	} else if errors.Is(err, errs.SharingNotFound) {
		common.ErrorPage(c, errors.New("the share does not exist"), 500)
	} else if errors.Is(err, errs.InvalidSharing) {
		common.ErrorPage(c, errors.New("the share has expired or is no longer valid"), 500)
	} else if errors.Is(err, errs.WrongShareCode) || errors.Is(err, errs.PermissionDenied) {
		common.ErrorPage(c, err, 403)
	} else if errors.Is(err, errs.WrongArchivePassword) {
		common.ErrorPage(c, err, 202)
	} else {
		common.ErrorPage(c, err, 500)
	}
	return true
}

type SharingResp struct {
	*model.Sharing
	CreatorName string `json:"creator"`
	CreatorRole int    `json:"creator_role"`
}

func GetSharing(c *gin.Context) {
	sid := c.Query("id")
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	s, err := op.GetSharingById(sid)
	if err != nil || (!user.IsAdmin() && s.Creator.ID != user.ID) {
		common.ErrorStrResp(c, "sharing not found", 404)
		return
	}
	common.SuccessResp(c, SharingResp{
		Sharing:     s,
		CreatorName: s.Creator.Username,
		CreatorRole: s.Creator.Role,
	})
}

func ListSharings(c *gin.Context) {
	var req model.PageReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	req.Validate()
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	var sharings []model.Sharing
	var total int64
	var err error
	if user.IsAdmin() {
		sharings, total, err = op.GetSharings(req.Page, req.PerPage)
	} else {
		sharings, total, err = op.GetSharingsByCreatorId(user.ID, req.Page, req.PerPage)
	}
	if err != nil {
		common.ErrorResp(c, err, 500, true)
		return
	}
	common.SuccessResp(c, common.PageResp{
		Content: utils.MustSliceConvert(sharings, func(s model.Sharing) SharingResp {
			return SharingResp{
				Sharing:     &s,
				CreatorName: s.Creator.Username,
				CreatorRole: s.Creator.Role,
			}
		}),
		Total: total,
	})
}

type UpdateSharingReq struct {
	Files       []string   `json:"files"`
	Expires     *time.Time `json:"expires"`
	Pwd         string     `json:"pwd"`
	MaxAccessed int        `json:"max_accessed"`
	Disabled    bool       `json:"disabled"`
	Remark      string     `json:"remark"`
	Readme      string     `json:"readme"`
	Header      string     `json:"header"`
	model.Sort
	CreatorName string `json:"creator"`
	Accessed    int    `json:"accessed"`
	ID          string `json:"id"`
	NewID       string `json:"new_id"`
}

var validSharingID = regexp.MustCompile(`^[\w\p{Han}\-]+$`)

func validateSharingID(id string) error {
	if len([]rune(id)) > 64 {
		return errors.New("share id must be at most 64 characters")
	}
	if !validSharingID.MatchString(id) {
		return errors.New("share id can only contain letters, numbers, underscores, hyphens, and CJK characters")
	}
	return nil
}

func UpdateSharing(c *gin.Context) {
	saveSharing(c, true)
}

func CreateSharing(c *gin.Context) {
	saveSharing(c, false)
}

func saveSharing(c *gin.Context, update bool) {
	var req UpdateSharingReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if len(req.Files) == 0 {
		common.ErrorStrResp(c, "must add at least 1 object", 400)
		return
	}
	if req.MaxAccessed < 0 || req.Accessed < 0 {
		common.ErrorStrResp(c, "visit counts must be non-negative", 400)
		return
	}
	req.OrderDirection = strings.ToLower(req.OrderDirection)
	if req.Expires != nil && req.Expires.IsZero() {
		req.Expires = nil
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	creator := user
	id := req.ID
	if update {
		s, err := op.GetSharingById(req.ID)
		if err != nil || (!user.IsAdmin() && s.CreatorId != user.ID) {
			common.ErrorStrResp(c, "sharing not found", 404)
			return
		}
		creator = s.Creator
		if req.NewID != "" {
			id = req.NewID
		}
	}
	// An administrator restoring backed-up shares supplies their original creator and ID.
	asCreator := user.IsAdmin() && req.CreatorName != ""
	if asCreator {
		var err error
		creator, err = op.GetUserByName(req.CreatorName)
		if err != nil {
			common.ErrorStrResp(c, "no such a user", 400)
			return
		}
	}
	if !asCreator && !user.CanShare() {
		common.ErrorStrResp(c, "permission denied", 403)
		return
	}
	if id != "" && (!update || id != req.ID) {
		if !user.CanCustomizeShareID() && !(asCreator && !update) {
			common.ErrorStrResp(c, "permission denied", 403)
			return
		}
		if err := validateSharingID(id); err != nil {
			common.ErrorResp(c, err, 400)
			return
		}
	}
	// Files from different directories appear side by side under one name.
	names := make(map[string]bool, len(req.Files))
	for i, file := range req.Files {
		if strings.TrimSpace(file) == "" || strings.ContainsRune(file, 0) {
			common.ErrorStrResp(c, "invalid share path", 400)
			return
		}
		file = utils.FixAndCleanPath(file)
		name := stdpath.Base(file)
		if len(req.Files) > 1 && (file == "/" || names[name]) {
			common.ErrorStrResp(c, "shared items must have distinct names and cannot include the root", 400)
			return
		}
		if _, err := sharing.CheckPath(creator, file); dealError(c, err) {
			return
		}
		names[name] = true
		req.Files[i] = file
	}
	s := &model.Sharing{
		SharingDB: &model.SharingDB{
			ID:          id,
			Expires:     req.Expires,
			Pwd:         req.Pwd,
			Accessed:    req.Accessed,
			MaxAccessed: req.MaxAccessed,
			Disabled:    req.Disabled,
			Sort:        req.Sort,
			Remark:      req.Remark,
			Readme:      req.Readme,
			Header:      req.Header,
		},
		Files:   req.Files,
		Creator: creator,
	}
	var err error
	if update {
		err = op.UpdateSharing(req.ID, s)
	} else {
		s.ID, err = op.CreateSharing(s)
	}
	if errors.Is(err, errs.SharingIDTaken) {
		common.ErrorResp(c, err, 409)
		return
	}
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, SharingResp{
		Sharing:     s,
		CreatorName: creator.Username,
		CreatorRole: creator.Role,
	})
}

func DeleteSharing(c *gin.Context) {
	sid := c.Query("id")
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	s, err := op.GetSharingById(sid)
	if err != nil || (!user.IsAdmin() && s.CreatorId != user.ID) {
		common.ErrorResp(c, err, 404)
		return
	}
	if err = op.DeleteSharing(sid); err != nil {
		common.ErrorResp(c, err, 500)
	} else {
		common.SuccessResp(c)
	}
}

func SetEnableSharing(disable bool) func(ctx *gin.Context) {
	return func(c *gin.Context) {
		sid := c.Query("id")
		user := c.Request.Context().Value(conf.UserKey).(*model.User)
		s, err := op.GetSharingById(sid)
		if err != nil || (!user.IsAdmin() && s.CreatorId != user.ID) {
			common.ErrorStrResp(c, "sharing not found", 404)
			return
		}
		if err = op.SetSharingDisabled(sid, disable); err != nil {
			common.ErrorResp(c, err, 500)
		} else {
			common.SuccessResp(c)
		}
	}
}
