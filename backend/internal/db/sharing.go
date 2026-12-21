package db

import (
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils/random"
	"github.com/pkg/errors"
	"gorm.io/gorm"
)

func GetSharingById(id string) (*model.SharingDB, error) {
	var s model.SharingDB
	if err := db.Where("id = ?", id).First(&s).Error; err != nil {
		return nil, errors.Wrapf(err, "failed get sharing")
	}
	return &s, nil
}

func GetSharings(pageIndex, pageSize int) (sharings []model.SharingDB, count int64, err error) {
	sharingDB := db.Model(&model.SharingDB{})
	if err := sharingDB.Count(&count).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get sharings count")
	}
	if err := sharingDB.Order(columnName("id")).Offset((pageIndex - 1) * pageSize).Limit(pageSize).Find(&sharings).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get find sharings")
	}
	return sharings, count, nil
}

func GetSharingsByCreatorId(creator uint, pageIndex, pageSize int) (sharings []model.SharingDB, count int64, err error) {
	sharingDB := db.Model(&model.SharingDB{})
	cond := model.SharingDB{CreatorId: creator}
	if err := sharingDB.Where(cond).Count(&count).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get sharings count")
	}
	if err := sharingDB.Where(cond).Order(columnName("id")).Offset((pageIndex - 1) * pageSize).Limit(pageSize).Find(&sharings).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get find sharings")
	}
	return sharings, count, nil
}

func CreateSharing(s *model.SharingDB) (string, error) {
	if s.ID == "" {
		id := random.String(8)
		for len(id) < 12 {
			old := model.SharingDB{
				ID: id,
			}
			if err := db.Where(old).First(&old).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				s.ID = id
				return id, errors.WithStack(db.Create(s).Error)
			} else if err != nil {
				return "", errors.WithStack(err)
			}
			id += random.String(1)
		}
		return "", errors.New("failed find valid id")
	}
	return s.ID, shareWriteError(s.ID, db.Create(s).Error)
}

func shareWriteError(id string, err error) error {
	if err != nil {
		if _, lookupErr := GetSharingById(id); lookupErr == nil {
			return errs.SharingIDTaken
		}
	}
	return errors.WithStack(err)
}

func UpdateSharing(oldID string, s *model.SharingDB) error {
	// Rename and update in one statement. A collision must leave the original
	// link, password and scope unchanged. Never recreate a deleted share.
	result := db.Model(&model.SharingDB{}).Where("id = ?", oldID).Select("*").Updates(s)
	if oldID != s.ID {
		return shareWriteError(s.ID, result.Error)
	}
	return errors.WithStack(result.Error)
}

func SetSharingDisabled(id string, disabled bool) error {
	return errors.WithStack(db.Model(&model.SharingDB{}).Where("id = ?", id).
		UpdateColumn("disabled", disabled).Error)
}

// Claim a visit without overwriting concurrent edits to the share. The limit
// and increment must be in the same statement for competing visitors.
func IncrementSharingAccess(s *model.SharingDB) error {
	result := db.Model(&model.SharingDB{}).
		Where("id = ? AND creator_id = ? AND disabled = ?", s.ID, s.CreatorId, false).
		Where("max_accessed <= 0 OR accessed < max_accessed").
		Where("expires IS NULL OR expires > ?", time.Now()).
		UpdateColumn("accessed", gorm.Expr("accessed + 1"))
	if result.Error != nil {
		return errors.WithStack(result.Error)
	}
	if result.RowsAffected == 0 {
		return errs.InvalidSharing
	}
	return nil
}

func DeleteSharingById(id string) error {
	s := model.SharingDB{ID: id}
	return errors.WithStack(db.Where(s).Delete(&s).Error)
}

func DeleteSharingsByCreatorId(creatorId uint) error {
	return errors.WithStack(db.Where("creator_id = ?", creatorId).Delete(&model.SharingDB{}).Error)
}
