package db

import (
	"context"
	stdpath "path"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/pkg/errors"
	"gorm.io/gorm"
)

// Storage paths use byte-wise comparison, independent of the database locale.
func searchPathColumn(name string) string {
	col := columnName(name)
	switch conf.Conf.Database.Type {
	case "mysql":
		return "CAST(" + col + " AS BINARY)"
	case "postgres":
		return col + ` COLLATE "C"`
	default:
		return col + " COLLATE BINARY"
	}
}

func whereInParent(parent string) *gorm.DB {
	if parent == "/" {
		return db.Where("1 = 1")
	}
	// Every descendant starts with parent + "/". In byte order the first
	// string after that entire prefix is parent + "0" (the byte after '/').
	col := searchPathColumn("parent")
	return db.Where(col+" = ?", parent).
		Or(col+" >= ? AND "+col+" < ?", parent+"/", parent+"0")
}

func CreateSearchNode(node *model.SearchNode) error {
	return db.Create(node).Error
}

func BatchCreateSearchNodes(nodes *[]model.SearchNode) error {
	return db.CreateInBatches(nodes, 1000).Error
}

func DeleteSearchNodesByParent(path string) error {
	path = utils.FixAndCleanPath(path)
	dir, name := stdpath.Dir(path), stdpath.Base(path)
	return db.Where(whereInParent(path)).
		Or(searchPathColumn("parent")+" = ? AND "+searchPathColumn("name")+" = ?", dir, name).
		Delete(&model.SearchNode{}).Error
}

func ClearSearchNodes() error {
	return db.Where("1 = 1").Delete(&model.SearchNode{}).Error
}

func CountSearchNodes(ctx context.Context) (uint64, error) {
	var count int64
	err := db.WithContext(ctx).Model(&model.SearchNode{}).Count(&count).Error
	return uint64(count), err
}

func GetSearchNodesByParent(parent string) ([]model.SearchNode, error) {
	var nodes []model.SearchNode
	if err := db.Where(searchPathColumn("parent")+" = ?", parent).Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func SearchNode(ctx context.Context, req model.SearchReq, useFullText bool) ([]model.SearchNode, int64, error) {
	searchDB := db.WithContext(ctx).Model(&model.SearchNode{}).Where(whereInParent(req.Parent))
	if !useFullText || conf.Conf.Database.Type == "sqlite3" {
		for _, keyword := range strings.Fields(req.Keywords) {
			searchDB = searchDB.Where("name LIKE ? ESCAPE '!'", "%"+likeEscaper.Replace(keyword)+"%")
		}
	} else {
		switch conf.Conf.Database.Type {
		case "mysql":
			searchDB = searchDB.Where("MATCH (name) AGAINST (? IN BOOLEAN MODE)", "'*"+req.Keywords+"*'")
		case "postgres":
			searchDB = searchDB.Where("to_tsvector(name) @@ plainto_tsquery(?)", req.Keywords)
		}
	}

	if req.Scope != 0 {
		searchDB = searchDB.Where("is_dir = ?", req.Scope == 1)
	}

	var count int64
	if err := searchDB.Count(&count).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get search items count")
	}
	var files []model.SearchNode
	if err := searchDB.Order("name asc").Order(searchPathColumn("parent")).Order(searchPathColumn("name")).
		Offset((req.Page - 1) * req.PerPage).Limit(req.PerPage).
		Find(&files).Error; err != nil {
		return nil, 0, err
	}
	return files, count, nil
}
