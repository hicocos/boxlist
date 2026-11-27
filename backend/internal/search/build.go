package search

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/search/searcher"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	mapset "github.com/deckarep/golang-set/v2"
	log "github.com/sirupsen/logrus"
)

var activeBuild atomic.Pointer[context.CancelFunc]

func Running() bool {
	return activeBuild.Load() != nil
}

func StopIndex() bool {
	cancel := activeBuild.Load()
	if cancel == nil {
		return false
	}
	(*cancel)()
	return true
}

// StartIndex reserves the job before any index entries can be removed.
func StartIndex(paths []string, maxDepth int, rebuild bool) error {
	engineMu.RLock()
	defer engineMu.RUnlock()
	if instance == nil {
		return errs.SearchNotAvailable
	}
	if !rebuild && !instance.Config().AutoUpdate {
		return fmt.Errorf("update is not supported for current index")
	}
	roots := make(map[string]bool, len(paths))
	var indexPaths []string
	for _, p := range paths {
		p = strings.TrimSuffix(p, "\r")
		if strings.TrimSpace(p) == "" {
			continue
		}
		p = utils.FixAndCleanPath(p)
		if !roots[p] {
			roots[p] = true
			indexPaths = append(indexPaths, p)
		}
	}
	if len(indexPaths) == 0 {
		return fmt.Errorf("at least one index path is required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !activeBuild.CompareAndSwap(nil, &cancel) {
		cancel()
		return errs.BuildIndexIsRunning
	}

	progress := model.IndexProgress{}
	if !rebuild {
		if previous, err := Progress(); err == nil {
			progress.ObjCount = previous.ObjCount
			progress.LastDoneTime = previous.LastDoneTime
		}
	}
	if err := WriteProgress(&progress); err != nil {
		cancel()
		activeBuild.Store(nil)
		return err
	}
	go func(engine searcher.Searcher) {
		defer activeBuild.Store(nil)
		defer cancel()
		err := prepareIndex(ctx, engine, indexPaths, rebuild)
		if err == nil {
			err = buildIndex(ctx, engine, indexPaths, roots, maxDepth, rebuild, &progress)
		}
		if ctx.Err() == nil {
			total, countErr := engine.Count(ctx)
			if countErr == nil {
				progress.ObjCount = total
			} else if err == nil {
				err = countErr
			}
		}
		if err != nil {
			progress.Error = err.Error()
			log.Errorf("build index for %v: %v", indexPaths, err)
		}
		now := time.Now()
		progress.LastDoneTime = &now
		progress.IsDone = true
		if err := WriteProgress(&progress); err != nil {
			log.Errorf("save final index progress: %v", err)
		}
	}(instance)
	return nil
}

func prepareIndex(ctx context.Context, engine searcher.Searcher, paths []string, rebuild bool) error {
	// Bleve replaces its open index on Clear. Wait for current readers
	// and automatic updates before changing the indexed tree.
	engineMu.Lock()
	defer engineMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if rebuild {
		return engine.Clear(ctx)
	}
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := engine.Del(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func buildIndex(ctx context.Context, engine searcher.Searcher, indexPaths []string, roots map[string]bool, maxDepth int, count bool, progress *model.IndexProgress) error {
	admin, err := op.GetAdmin()
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, conf.UserKey, admin)
	ignorePaths := currentIgnorePaths()
	batch := make([]model.SearchNode, 0, searchBatchSize)
	var firstReadErr error
	recordReadError := func(p string, err error) {
		err = fmt.Errorf("read %s for indexing: %w", p, err)
		if firstReadErr == nil {
			firstReadErr = err
		}
		log.Warn(err)
	}
	lastProgress := time.Now()
	flush := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		if err := engine.BatchIndex(ctx, batch); err != nil {
			return err
		}
		if count {
			progress.ObjCount += uint64(len(batch))
			if time.Since(lastProgress) >= 5*time.Second {
				if err := WriteProgress(progress); err != nil {
					return err
				}
				lastProgress = time.Now()
			}
		}
		clear(batch)
		batch = batch[:0]
		return nil
	}
	for _, root := range indexPaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := fs.Get(ctx, root, &fs.GetArgs{})
		if err != nil {
			recordReadError(root, err)
			continue
		}
		err = fs.WalkFS(ctx, maxDepth, root, info, func(p string, obj model.Obj, readErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if readErr != nil {
				recordReadError(p, readErr)
				return nil
			}
			storage, _, _ := op.GetStorageAndActualPath(p)
			if (p != root && roots[p]) || isIgnoredPath(p, ignorePaths) || (storage != nil && storage.GetStorage().DisableIndex) {
				if obj.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if p != "/" {
				batch = append(batch, searchNode(path.Dir(p), obj))
			}
			if len(batch) == cap(batch) || (count && time.Since(lastProgress) >= 5*time.Second) {
				return flush()
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return errors.Join(flush(), firstReadErr)
}

func Clear(ctx context.Context) error {
	engineMu.Lock()
	defer engineMu.Unlock()
	if Running() {
		return errs.BuildIndexIsRunning
	}
	if instance == nil {
		return errs.SearchNotAvailable
	}
	if err := instance.Clear(ctx); err != nil {
		return err
	}
	return WriteProgress(&model.IndexProgress{IsDone: true})
}

func Update(ctx context.Context, parent string, objs []model.Obj) {
	engineMu.RLock()
	defer engineMu.RUnlock()
	if instance == nil || Running() || !instance.Config().AutoUpdate || !setting.GetBool(conf.AutoUpdateIndex) {
		return
	}
	ignorePaths := currentIgnorePaths()
	if isIgnoredPath(parent, ignorePaths) {
		return
	}
	if len(ignorePaths) != 0 {
		included := make([]model.Obj, 0, len(objs))
		for _, obj := range objs {
			if !isIgnoredPath(path.Join(parent, obj.GetName()), ignorePaths) {
				included = append(included, obj)
			}
		}
		objs = included
	}
	// only update when index have built
	progress, err := Progress()
	if err != nil {
		log.Errorf("update search index error while get progress: %+v", err)
		return
	}
	if !progress.IsDone {
		return
	}

	// Use task queue for Meilisearch to avoid race conditions with async indexing
	if msInstance, ok := instance.(interface {
		EnqueueUpdate(parent string, objs []model.Obj)
	}); ok {
		// Enqueue task for async processing (diff calculation happens at consumption time)
		msInstance.EnqueueUpdate(parent, objs)
		return
	}

	unlock := lockUpdate(parent)
	defer unlock()

	nodes, err := instance.Get(ctx, parent)
	if err != nil {
		log.Errorf("update search index error while get nodes: %+v", err)
		return
	}
	now := mapset.NewSet[string]()
	for i := range objs {
		now.Add(objs[i].GetName())
	}
	old := mapset.NewSet[string]()
	for i := range nodes {
		old.Add(nodes[i].Name)
	}
	// delete data that no longer exists
	toDelete := old.Difference(now)
	toAdd := now.Difference(old)
	for i := range nodes {
		if toDelete.Contains(nodes[i].Name) && !op.HasStorage(path.Join(parent, nodes[i].Name)) {
			log.Debugf("delete index: %s", path.Join(parent, nodes[i].Name))
			err = instance.Del(ctx, path.Join(parent, nodes[i].Name))
			if err != nil {
				log.Errorf("update search index error while del old node: %+v", err)
				return
			}
		}
	}
	// collect files and folders to add in batch
	var toAddObjs []model.SearchNode
	for i := range objs {
		if toAdd.Contains(objs[i].GetName()) {
			log.Debugf("add index: %s", path.Join(parent, objs[i].GetName()))
			toAddObjs = append(toAddObjs, searchNode(parent, objs[i]))
		}
	}
	// batch index all files and folders at once
	if len(toAddObjs) > 0 {
		err = instance.BatchIndex(ctx, toAddObjs)
		if err != nil {
			log.Errorf("update search index error while batch index new nodes: %+v", err)
			return
		}
	}
}

func init() {
	op.RegisterObjsUpdateHook(Update)
}
