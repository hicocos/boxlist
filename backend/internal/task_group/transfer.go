package task_group

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"golang.org/x/time/rate"
)

// One move and all of its child tasks share this result. Unrelated transfers
// may finish in the same destination group.
type MoveSource struct {
	SrcMountPath string
	SrcPath      string
	DstMountPath string
	mu           sync.Mutex
	failed       bool
	copied       map[string]movedObject
	skipped      map[string]struct{}
}

type movedObject struct {
	dstPath  string
	id       string
	size     int64
	modified time.Time
	hash     utils.HashInfo
	dir      bool
}

func (m *MoveSource) Record(srcPath, dstPath string, obj model.Obj) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return
	}
	if m.copied == nil {
		m.copied = make(map[string]movedObject)
	}
	m.copied[srcPath] = movedObject{
		dstPath: dstPath, id: obj.GetID(), size: obj.GetSize(),
		modified: obj.ModTime(), hash: obj.GetHash(), dir: obj.IsDir(),
	}
}

func (m *MoveSource) RecordSkipped(srcPath string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return
	}
	if m.skipped == nil {
		m.skipped = make(map[string]struct{})
	}
	m.skipped[srcPath] = struct{}{}
}

func (m *MoveSource) Fail() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed = true
	m.copied = nil
	m.skipped = nil
}

func (m *MoveSource) takeCompleted() (map[string]movedObject, map[string]struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	objects := m.copied
	skipped := m.skipped
	m.copied = nil
	m.skipped = nil
	return objects, skipped
}

func (o movedObject) matchesFile(obj model.Obj) bool {
	if o.size >= 0 && obj.GetSize() >= 0 && o.size != obj.GetSize() {
		return false
	}
	for algorithm, digest := range o.hash.All() {
		other := obj.GetHash().GetHash(algorithm)
		if digest != "" && other != "" && !strings.EqualFold(digest, other) {
			return false
		}
	}
	return true
}

// ActualPath
type DstPathToHook string

func HookAndRemove(ctx context.Context, dstPath string, payloads ...any) {
	for _, payload := range payloads {
		move, ok := payload.(*MoveSource)
		if !ok {
			continue
		}
		copied, skipped := move.takeCompleted()
		if len(copied) == 0 {
			continue
		}
		srcStorage, err := op.GetStorageByMountPath(move.SrcMountPath)
		if err != nil {
			log.Error(errors.WithMessage(err, "failed get src storage"))
			continue
		}
		dstStorage, err := op.GetStorageByMountPath(move.DstMountPath)
		if err != nil {
			log.Error(errors.WithMessage(err, "failed get dst storage"))
			continue
		}
		record := copied[move.SrcPath]
		if err := refreshMoveDirectory(ctx, srcStorage, path.Dir(move.SrcPath)); err != nil {
			log.Error(err)
			continue
		}
		if err := refreshMoveDirectory(ctx, dstStorage, path.Dir(record.dstPath)); err != nil {
			log.Error(err)
			continue
		}
		if _, err := verifyAndRemove(ctx, srcStorage, dstStorage, move.SrcPath, copied, skipped); err != nil {
			log.Error(err)
		}
	}
	if !setting.GetBool(conf.HandleHookAfterWriting) {
		return
	}
	dstStorage, dstActualPath, err := op.GetStorageAndActualPath(dstPath)
	if err != nil {
		log.Error(errors.WithMessage(err, "failed get dst storage"))
		return
	}
	dstHandleHookLimit := setting.GetFloat(conf.HandleHookRateLimit, .0)
	var listLimiter *rate.Limiter
	if dstHandleHookLimit > .0 {
		listLimiter = rate.NewLimiter(rate.Limit(dstHandleHookLimit), 1)
	}
	hookedPaths := make(map[string]struct{})
	handleHook := func(actualPath string) {
		if _, ok := hookedPaths[actualPath]; ok {
			return
		}
		if listLimiter != nil {
			_ = listLimiter.Wait(ctx)
		}
		files, e := op.List(ctx, dstStorage, actualPath, model.ListArgs{SkipHook: true})
		if e != nil {
			log.Errorf("failed handle objs update hook: %v", e)
		} else {
			op.HandleObjsUpdateHook(ctx, utils.GetFullPath(dstStorage.GetStorage().MountPath, actualPath), files)
			hookedPaths[actualPath] = struct{}{}
		}
	}
	handleHook(dstActualPath)
	for _, payload := range payloads {
		if p, ok := payload.(DstPathToHook); ok {
			handleHook(string(p))
		}
	}
}

func refreshMoveDirectory(ctx context.Context, storage driver.Driver, dir string) error {
	if storage.Config().NoCache {
		return nil
	}
	_, err := op.List(ctx, storage, dir, model.ListArgs{Refresh: true, SkipHook: true})
	return err
}

func hasSkippedUnder(skipped map[string]struct{}, dirPath string) bool {
	if len(skipped) == 0 {
		return false
	}
	prefix := strings.TrimSuffix(dirPath, "/") + "/"
	for p := range skipped {
		if p == dirPath || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func verifyAndRemove(ctx context.Context, srcStorage, dstStorage driver.Driver, srcPath string, copied map[string]movedObject, skipped map[string]struct{}) (bool, error) {
	if _, ok := skipped[srcPath]; ok {
		return true, nil
	}
	record, ok := copied[srcPath]
	if !ok {
		return true, fmt.Errorf("source [%s] was not in the completed move", srcPath)
	}
	srcObj, err := op.GetUnwrap(ctx, srcStorage, srcPath)
	if err != nil {
		return true, errors.WithMessagef(err, "failed get src [%s] file", path.Join(srcStorage.GetStorage().MountPath, srcPath))
	}

	dstObjPath := record.dstPath
	dstObj, err := op.GetUnwrap(ctx, dstStorage, dstObjPath)
	if err != nil {
		return true, errors.WithMessagef(err, "failed get dst [%s] file", path.Join(dstStorage.GetStorage().MountPath, dstObjPath))
	}

	if record.dir != srcObj.IsDir() || record.dir != dstObj.IsDir() {
		return true, fmt.Errorf("source [%s] and destination [%s] have different types", srcPath, dstObjPath)
	}
	if record.id != "" && record.id != srcObj.GetID() {
		return true, fmt.Errorf("source [%s] was replaced after transfer", srcPath)
	}
	// A link or mount may have changed since the copy. Never remove the
	// source when both names now refer to the same object.
	if err := op.CheckTransfer(srcStorage, srcPath, dstStorage, dstObjPath); err != nil {
		return true, err
	}
	if !record.dir {
		if (!record.modified.IsZero() && !record.modified.Equal(srcObj.ModTime())) || !record.matchesFile(srcObj) || !record.matchesFile(dstObj) {
			return true, fmt.Errorf("source [%s] or destination [%s] changed after transfer", srcPath, dstObjPath)
		}
		err = op.Remove(ctx, srcStorage, srcPath)
		if err != nil {
			return true, fmt.Errorf("failed remove %s: %+v", path.Join(srcStorage.GetStorage().MountPath, srcPath), err)
		}
		return false, nil
	}

	// Verify directory
	if links, ok := srcStorage.(driver.DirectoryLinks); ok {
		linked, err := links.IsDirectoryLink(srcObj)
		if err != nil {
			return true, err
		}
		if linked {
			if hasSkippedUnder(skipped, srcPath) {
				return true, nil
			}
			err = op.RemoveEmptyDir(ctx, srcStorage, srcPath)
			return err != nil, err
		}
	}
	srcObjs, err := op.List(ctx, srcStorage, srcPath, model.ListArgs{Refresh: true, SkipHook: true})
	if err != nil {
		return true, errors.WithMessagef(err, "failed list src [%s] objs", path.Join(srcStorage.GetStorage().MountPath, srcPath))
	}
	if err := refreshMoveDirectory(ctx, dstStorage, dstObjPath); err != nil {
		return true, err
	}

	hasErr := false
	keptChildren := false
	for _, obj := range srcObjs {
		srcSubPath := path.Join(srcPath, obj.GetName())
		kept, err := verifyAndRemove(ctx, srcStorage, dstStorage, srcSubPath, copied, skipped)
		if err != nil {
			log.Error(err)
			hasErr = true
		}
		if kept {
			keptChildren = true
		}
	}
	if hasErr {
		return true, errors.Errorf("some subitems of [%s] failed to verify and remove", path.Join(srcStorage.GetStorage().MountPath, srcPath))
	}
	if keptChildren {
		return true, nil
	}
	err = op.RemoveEmptyDir(ctx, srcStorage, srcPath)
	if err != nil {
		return true, fmt.Errorf("failed remove %s: %+v", path.Join(srcStorage.GetStorage().MountPath, srcPath), err)
	}
	return false, nil
}

var TransferCoordinator *TaskGroupCoordinator = NewTaskGroupCoordinator("HookAndRemove", HookAndRemove)
