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
	rules           []model.Meta
	exact           map[string]*model.Meta
	folded          map[string]*model.Meta
	readChildren    map[string]map[string]bool
	restrictedBelow map[string][]*model.Meta
}

var metaSnapshotMu sync.Mutex // serializes loads and metadata edits
var metaSnapshot atomic.Pointer[metaIndex]

func newMetaIndex(rules []model.Meta) *metaIndex {
	idx := &metaIndex{
		rules:           rules,
		exact:           make(map[string]*model.Meta, len(rules)),
		folded:          make(map[string]*model.Meta, len(rules)),
		readChildren:    make(map[string]map[string]bool),
		restrictedBelow: make(map[string][]*model.Meta),
	}
	for i := range rules {
		rule := &rules[i]
		idx.exact[rule.Path] = rule
		key := utils.FoldPath(utils.FixAndCleanPath(rule.Path))
		if len(rule.ReadUsers) > 0 && key != "/" {
			dir := stdpath.Dir(key)
			if idx.readChildren[dir] == nil {
				idx.readChildren[dir] = make(map[string]bool)
			}
			idx.readChildren[dir][stdpath.Base(key)] = true
		}
		if key != "/" && (len(rule.ReadUsers) > 0 || len(rule.WriteUsers) > 0) {
			for dir := stdpath.Dir(key); ; dir = stdpath.Dir(dir) {
				idx.restrictedBelow[dir] = append(idx.restrictedBelow[dir], rule)
				if dir == "/" {
					break
				}
			}
		}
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

// GetMetaResolver pins one immutable snapshot for a search. Resolving a row
// must not borrow a second database connection while the cursor is open.
// A nil resolver means the snapshot contains no rules.
func GetMetaResolver() (func(string) (*model.Meta, error), error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, err
	}
	if len(idx.rules) == 0 {
		return nil, nil
	}
	return idx.nearest, nil
}

// GetChildReadRules returns the inherited rule and a read-only set of folded
// child names with an explicit read rule. Exact spelling is resolved by nearest.
func GetChildReadRules(dir string) (*model.Meta, map[string]bool, error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, nil, err
	}
	parent, err := idx.nearest(dir)
	if err != nil && err != errs.MetaNotFound {
		return nil, nil, err
	}
	return parent, idx.readChildren[utils.FoldPath(utils.FixAndCleanPath(dir))], nil
}

// GetRestrictedDescendants returns a read-only view of explicit user rules
// below a directory. A native folder operation can affect all of them at once.
func GetRestrictedDescendants(dir string) ([]*model.Meta, error) {
	idx, err := getMetaIndex()
	if err != nil {
		return nil, err
	}
	if len(idx.restrictedBelow) == 0 {
		return nil, nil
	}
	return idx.restrictedBelow[utils.FoldPath(utils.FixAndCleanPath(dir))], nil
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
