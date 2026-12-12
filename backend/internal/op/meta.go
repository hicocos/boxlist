package op

import (
	"fmt"
	stdpath "path"
	"sync"
	"sync/atomic"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

// Index the rules, never the unbounded set of paths visited by a listing or
// search. Published indexes are immutable, including their backing slice.
type metaIndex struct {
	rules  []model.Meta
	exact  map[string]*model.Meta
	folded map[string]*model.Meta
}

var metaSnapshotMu sync.Mutex // serializes loads and metadata edits
var metaSnapshot atomic.Pointer[metaIndex]

func newMetaIndex(rules []model.Meta) *metaIndex {
	idx := &metaIndex{
		rules:  rules,
		exact:  make(map[string]*model.Meta, len(rules)),
		folded: make(map[string]*model.Meta, len(rules)),
	}
	for i := range rules {
		rule := &rules[i]
		idx.exact[rule.Path] = rule
		key := utils.FoldPath(utils.FixAndCleanPath(rule.Path))
		if _, exists := idx.folded[key]; exists {
			idx.folded[key] = nil // ambiguous unless the exact spelling matches
		} else {
			idx.folded[key] = rule
		}
	}
	return idx
}

func (idx *metaIndex) nearest(path string) (*model.Meta, error) {
	if len(idx.rules) == 0 {
		return nil, errs.MetaNotFound
	}
	path = utils.FixAndCleanPath(path)
	folded := utils.FoldPath(path)
	for {
		if rule := idx.exact[path]; rule != nil {
			return rule, nil
		}
		if rule, ok := idx.folded[folded]; ok {
			if rule == nil {
				return nil, fmt.Errorf("multiple metas match %q case-insensitively", path)
			}
			return rule, nil
		}
		if path == "/" {
			return nil, errs.MetaNotFound
		}
		path, folded = stdpath.Dir(path), stdpath.Dir(folded)
	}
}

func getMetaIndex() (*metaIndex, error) {
	if idx := metaSnapshot.Load(); idx != nil {
		return idx, nil
	}
	metaSnapshotMu.Lock()
	defer metaSnapshotMu.Unlock()
	if idx := metaSnapshot.Load(); idx != nil {
		return idx, nil
	}
	rules, err := db.GetAllMetas()
	if err != nil {
		return nil, err
	}
	idx := newMetaIndex(rules)
	metaSnapshot.Store(idx)
	return idx, nil
}

func GetNearestMeta(path string) (*model.Meta, error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, err
	}
	return idx.nearest(path)
}

// GetMetaSnapshot returns a read-only view of the current metadata rules.
func GetMetaSnapshot() ([]model.Meta, error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, err
	}
	return idx.rules, nil
}

func GetMetaByPath(path string) (*model.Meta, error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, err
	}
	if rule := idx.exact[utils.FixAndCleanPath(path)]; rule != nil {
		return rule, nil
	}
	return nil, errs.MetaNotFound
}

func DeleteMetaById(id uint) error {
	metaSnapshotMu.Lock()
	defer metaSnapshotMu.Unlock()
	if _, err := db.GetMetaById(id); err != nil {
		return err
	}
	metaSnapshot.Store(nil)
	return db.DeleteMetaById(id)
}

func UpdateMeta(u *model.Meta) error {
	u.Path = utils.FixAndCleanPath(u.Path)
	metaSnapshotMu.Lock()
	defer metaSnapshotMu.Unlock()
	if _, err := db.GetMetaById(u.ID); err != nil {
		return err
	}
	metaSnapshot.Store(nil)
	return db.UpdateMeta(u)
}

func CreateMeta(u *model.Meta) error {
	u.Path = utils.FixAndCleanPath(u.Path)
	metaSnapshotMu.Lock()
	defer metaSnapshotMu.Unlock()
	metaSnapshot.Store(nil)
	return db.CreateMeta(u)
}

func GetMetaById(id uint) (*model.Meta, error) {
	return db.GetMetaById(id)
}

func GetMetas(pageIndex, pageSize int) (metas []model.Meta, count int64, err error) {
	return db.GetMetas(pageIndex, pageSize)
}
