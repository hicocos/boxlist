package handles

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/audiotags"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

var audioMetadataReads = make(chan struct{}, 6)

func audioMetadataKey(path string, obj model.Obj) string {
	path = utils.FixAndCleanPath(path)
	storage := op.GetSingleStorage(path)
	if storage == nil {
		return ""
	}
	for source := obj; source != nil; {
		if versioned, ok := source.(interface{ GetETag() string }); ok {
			if etag := strings.Trim(versioned.GetETag(), "\""); etag != "" {
				return audioMetadataDigest(storage, path, "etag", etag)
			}
		}
		wrapped, ok := source.(model.ObjUnwrap)
		if !ok {
			break
		}
		source = wrapped.Unwrap()
	}
	if hash := obj.GetHash(); len(hash.Export()) > 0 {
		return audioMetadataDigest(storage, path, "hash", hash.String())
	}
	if obj.ModTime().IsZero() {
		return ""
	}
	return audioMetadataDigest(storage, path, "stat", fmt.Sprintf("%d/%d", obj.GetSize(), obj.ModTime().UnixNano()))
}

func audioMetadataDigest(storage *model.Storage, path, kind, version string) string {
	key := fmt.Sprintf("%d/%d/%q/%s/%q", storage.ID, storage.Modified.UnixNano(), path, kind, version)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func supportedAudioObject(obj model.Obj) bool {
	return !obj.IsDir() && obj.GetSize() >= 11 && audiotags.Supported(obj.GetName())
}

// Reuse the directory authorization for ordinary children. Explicit file
// rules still go through the same lookup used by the single-file endpoint.
func audioListAccess(user *model.User, directoryMeta *model.Meta, password string) func(string) bool {
	var rules []model.Meta
	var loaded bool
	var loadErr error
	return func(path string) bool {
		if !loaded {
			rules, loadErr = op.GetMetaSnapshot()
			loaded = true
		}
		if loadErr != nil {
			return false
		}
		path = utils.FixAndCleanPath(path)
		meta := directoryMeta
		if slices.ContainsFunc(rules, func(rule model.Meta) bool {
			return strings.EqualFold(utils.FixAndCleanPath(rule.Path), path)
		}) {
			var err error
			meta, err = op.GetNearestMeta(path)
			if err != nil && !errors.Is(errors.Cause(err), errs.MetaNotFound) {
				return false
			}
		}
		return common.CanAccess(user, meta, path, password)
	}
}

func attachCachedAudioMetadata(c *gin.Context, response []ObjResp, objs []model.Obj, pathFor func(string) string, allowed func(string) bool) {
	type lookup struct {
		path string
		key  string
		slot int
	}
	var lookups []lookup
	var keys []string
	for i, obj := range objs {
		if !supportedAudioObject(obj) {
			continue
		}
		path := pathFor(obj.GetName())
		if path != "" {
			if key := audioMetadataKey(path, obj); key != "" {
				keys = append(keys, key)
				lookups = append(lookups, lookup{path, key, i})
			}
		}
	}
	if len(keys) == 0 {
		return
	}
	entries, err := db.GetAudioMetadata(c.Request.Context(), keys)
	if err != nil {
		log.WithError(err).Warn("read audio metadata cache")
		return
	}
	for _, item := range lookups {
		if tags, ok := entries[item.key]; ok && allowed(item.path) {
			response[item.slot].AudioMetadata = &tags
		}
	}
}

func audioMetadataFor(c *gin.Context, path string, obj model.Obj) *audiotags.Metadata {
	if !supportedAudioObject(obj) {
		return &audiotags.Metadata{}
	}
	ctx := c.Request.Context()
	key := audioMetadataKey(path, obj)
	if key != "" {
		entries, err := db.GetAudioMetadata(ctx, []string{key})
		if err != nil {
			log.WithError(err).Warn("read audio metadata cache")
		} else if cached, ok := entries[key]; ok {
			return &cached
		}
	}
	select {
	case audioMetadataReads <- struct{}{}:
		defer func() { <-audioMetadataReads }()
	default:
		return nil
	}

	link, file, err := fs.Link(ctx, path, model.LinkArgs{IP: c.ClientIP(), Header: c.Request.Header})
	if err != nil {
		return nil
	}
	defer link.Close()
	metadata, err := audiotags.Read(ctx, link, file.GetSize())
	if err != nil {
		return nil
	}
	// Use the version returned by Link, since the file may have changed since Get.
	if key := audioMetadataKey(path, file); key != "" {
		if err := db.SaveAudioMetadata(ctx, key, metadata); err != nil {
			log.WithError(err).Warn("save audio metadata cache")
		}
	}
	return &metadata
}
