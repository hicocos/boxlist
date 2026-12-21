package op

import (
	"fmt"
	stdpath "path"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/singleflight"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/go-cache"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

func makeJoined(sdb []model.SharingDB) []model.Sharing {
	creator := make(map[uint]*model.User)
	return utils.MustSliceConvert(sdb, func(s model.SharingDB) model.Sharing {
		var c *model.User
		var ok bool
		if c, ok = creator[s.CreatorId]; !ok {
			var err error
			if c, err = GetUserById(s.CreatorId); err != nil {
				c = nil
			} else {
				creator[s.CreatorId] = c
			}
		}
		var files []string
		if err := utils.Json.UnmarshalFromString(s.FilesRaw, &files); err != nil {
			files = make([]string, 0)
		}
		return model.Sharing{
			SharingDB: &s,
			Files:     files,
			Creator:   c,
		}
	})
}

var sharingCache = cache.NewMemCache(cache.WithShards[*model.Sharing](8))
var sharingG singleflight.Group[*model.Sharing]

const accessCountDelay = 30 * time.Minute

var visits = cache.NewMemCache[time.Time]()
var countVisit singleflight.Group[struct{}]

// Each IP consumes one visit per window, across listing, preview and download.
// The share ID alone records when old visits were invalidated (e.g. ID reuse).
func alreadyVisited(id, ip string) bool {
	if ip == "" {
		return false
	}
	start, ok := visits.Get(id + ":" + ip)
	if !ok {
		return false
	}
	reset, _ := visits.Get(id)
	return start.After(reset)
}

func resetVisits(id string) {
	visits.Set(id, time.Now(), cache.WithEx[time.Time](accessCountDelay))
}

func SharingValidFor(s *model.Sharing, ip string) bool {
	return s.ValidFor(s.MaxAccessed > 0 && alreadyVisited(s.ID, ip)) && sharingPathsInScope(s)
}

// A multi-file share has a synthetic root, so validate its scope even when
// there is no individual path to unwrap. An admin may have moved the owner.
func sharingPathsInScope(s *model.Sharing) bool {
	if s.Creator.IsAdmin() {
		return true
	}
	for _, file := range s.Files {
		if !utils.IsSubPath(s.Creator.BasePath, file) {
			return false
		}
	}
	return true
}

func CountSharingAccess(s *model.Sharing, ip string) error {
	key := s.ID + ":" + ip
	_, err, _ := countVisit.Do(key, func() (struct{}, error) {
		if alreadyVisited(s.ID, ip) {
			return struct{}{}, nil
		}
		start := time.Now()
		if err := db.IncrementSharingAccess(s.SharingDB); err != nil {
			return struct{}{}, err
		}
		visits.Set(key, start, cache.WithEx[time.Time](accessCountDelay))
		return struct{}{}, nil
	})
	return err
}

func GetSharingById(id string, refresh ...bool) (*model.Sharing, error) {
	if !utils.IsBool(refresh...) {
		if sharing, ok := sharingCache.Get(id); ok {
			log.Debugf("use cache when get sharing %s", id)
			return sharing, nil
		}
	}
	sharing, err, _ := sharingG.Do(id, func() (*model.Sharing, error) {
		s, err := db.GetSharingById(id)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed get sharing [%s]", id)
		}
		creator, err := GetUserById(s.CreatorId)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed get sharing creator [%s]", id)
		}
		var files []string
		if err = utils.Json.UnmarshalFromString(s.FilesRaw, &files); err != nil {
			files = make([]string, 0)
		}
		return &model.Sharing{
			SharingDB: s,
			Files:     files,
			Creator:   creator,
		}, nil
	})
	return sharing, err
}

func GetSharings(pageIndex, pageSize int) ([]model.Sharing, int64, error) {
	s, cnt, err := db.GetSharings(pageIndex, pageSize)
	if err != nil {
		return nil, 0, errors.WithStack(err)
	}
	return makeJoined(s), cnt, nil
}

func GetSharingsByCreatorId(userId uint, pageIndex, pageSize int) ([]model.Sharing, int64, error) {
	s, cnt, err := db.GetSharingsByCreatorId(userId, pageIndex, pageSize)
	if err != nil {
		return nil, 0, errors.WithStack(err)
	}
	return makeJoined(s), cnt, nil
}

func GetSharingUnwrapPath(sharing *model.Sharing, path string) (unwrapPath string, err error) {
	if len(sharing.Files) == 0 {
		return "", errors.New("cannot get actual path of an invalid sharing")
	}
	if sharing.Creator != nil && !sharingPathsInScope(sharing) {
		return "", errs.InvalidSharing
	}
	if len(sharing.Files) == 1 {
		return stdpath.Join(sharing.Files[0], path), nil
	}
	path = utils.FixAndCleanPath(path)[1:]
	if len(path) == 0 {
		return "", errors.New("cannot get actual path of a sharing root path")
	}
	mapPath := ""
	child, rest, _ := strings.Cut(path, "/")
	for _, c := range sharing.Files {
		if child == stdpath.Base(c) {
			mapPath = c
			break
		}
	}
	if mapPath == "" {
		return "", fmt.Errorf("failed find child [%s] of sharing [%s]", child, sharing.ID)
	}
	return stdpath.Join(mapPath, rest), nil
}

func CreateSharing(sharing *model.Sharing) (id string, err error) {
	sharing.CreatorId = sharing.Creator.ID
	sharing.FilesRaw, err = utils.Json.MarshalToString(utils.MustSliceConvert(sharing.Files, utils.FixAndCleanPath))
	if err != nil {
		return "", errors.WithStack(err)
	}
	id, err = db.CreateSharing(sharing.SharingDB)
	if err == nil {
		resetVisits(id)
	}
	return id, err
}

func UpdateSharing(oldID string, sharing *model.Sharing) error {
	sharing.CreatorId = sharing.Creator.ID
	files, err := utils.Json.MarshalToString(utils.MustSliceConvert(sharing.Files, utils.FixAndCleanPath))
	if err != nil {
		return errors.WithStack(err)
	}
	sharing.FilesRaw = files
	if err := db.UpdateSharing(oldID, sharing.SharingDB); err != nil {
		return err
	}
	sharingCache.Del(oldID)
	if oldID != sharing.ID {
		resetVisits(oldID)
	}
	if oldID != sharing.ID || sharing.Disabled || sharing.Accessed == 0 {
		resetVisits(sharing.ID)
	}
	return nil
}

func SetSharingDisabled(id string, disabled bool) error {
	if err := db.SetSharingDisabled(id, disabled); err != nil {
		return err
	}
	sharingCache.Del(id)
	resetVisits(id)
	return nil
}

func DeleteSharing(sid string) error {
	sharingCache.Del(sid)
	return db.DeleteSharingById(sid)
}

func DeleteSharingsByCreatorId(creatorId uint) error {
	return db.DeleteSharingsByCreatorId(creatorId)
}
