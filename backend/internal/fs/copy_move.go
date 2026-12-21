package fs

import (
	"context"
	"fmt"
	stdpath "path"
	"sync/atomic"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/internal/task"
	"github.com/OpenListTeam/OpenList/v4/internal/task_group"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/tache"
	"github.com/pkg/errors"
)

type taskType uint8

func (t taskType) String() string {
	switch t {
	case copy:
		return "copy"
	case move:
		return "move"
	case merge:
		return "merge"
	case moveMerge:
		return "move_merge"
	default:
		return "unknown"
	}
}

const (
	copy taskType = iota
	move
	merge
	moveMerge
)

type FileTransferTask struct {
	TaskData
	TaskType   taskType
	dstName    string // Only the root of a synchronous transfer can be renamed.
	groupID    string
	moveSource *task_group.MoveSource
	started    atomic.Bool
	settled    atomic.Bool
}

func (t *FileTransferTask) GetName() string {
	return fmt.Sprintf("%s [%s](%s) to [%s](%s)", t.TaskType, t.SrcStorageMp, t.SrcActualPath, t.DstStorageMp, t.DstActualPath)
}

func (t *FileTransferTask) Run() error {
	if t.groupID == "" {
		// Persisted tasks restore only their public fields.
		t.startTransferGroup()
	}
	t.started.Store(true)
	if err := t.Ctx().Err(); err != nil {
		return err
	}
	if t.SrcStorage == nil || t.DstStorage == nil {
		src, err := op.GetStorageByMountPath(t.SrcStorageMp)
		if err != nil {
			return err
		}
		dst, err := op.GetStorageByMountPath(t.DstStorageMp)
		if err != nil {
			return err
		}
		t.SrcStorage, t.DstStorage = src, dst
	}

	t.ClearEndTime()
	t.SetStartTime(time.Now())
	defer func() { t.SetEndTime(time.Now()) }()
	return t.RunWithNextTaskCallback(func(nextTask *FileTransferTask) error {
		task_group.TransferCoordinator.AddTask(t.groupID, nil)
		if t.TaskType == copy || t.TaskType == merge {
			CopyTaskManager.Add(nextTask)
		} else {
			MoveTaskManager.Add(nextTask)
		}
		return nil
	})
}

func (t *FileTransferTask) OnSucceeded() {
	t.finish(true)
}

func (t *FileTransferTask) OnFailed() {
	t.finish(false)
}

func (t *FileTransferTask) finish(success bool) {
	if t.settled.Swap(true) {
		return
	}
	if !success && t.moveSource != nil {
		t.moveSource.Fail()
	}
	task_group.TransferCoordinator.Done(context.WithoutCancel(t.Ctx()), t.groupID, success)
}

func (t *FileTransferTask) Cancel() {
	t.TaskData.Cancel()
	// A task canceled before its worker starts receives no terminal hook.
	if !t.started.Load() && t.Ctx().Err() != nil && t.groupID != "" {
		t.finish(false)
	}
}

func (t *FileTransferTask) SetRetry(retry int, maxRetry int) {
	t.TaskData.SetRetry(retry, maxRetry)
	if retry == 0 && t.GetState() == tache.StateWaitingRetry && t.Ctx().Err() == nil {
		t.startTransferGroup()
	}
}

func (t *FileTransferTask) startTransferGroup() {
	t.started.Store(false)
	t.settled.Store(false)
	t.groupID = stdpath.Join(t.DstStorageMp, t.DstActualPath)
	if t.TaskType == move || t.TaskType == moveMerge {
		t.moveSource = &task_group.MoveSource{
			SrcMountPath: t.SrcStorageMp, SrcPath: t.SrcActualPath,
			DstMountPath: t.DstStorageMp,
		}
		task_group.TransferCoordinator.AddTask(t.groupID, t.moveSource)
		return
	}
	task_group.TransferCoordinator.AddTask(t.groupID, nil)
}

func transfer(ctx context.Context, taskType taskType, srcObjPath, dstDirPath string, skipHook ...bool) (task.TaskExtensionInfo, error) {
	return transferNamed(ctx, taskType, srcObjPath, dstDirPath, "", skipHook...)
}

// CheckTransferPaths lets batch operations reject aliases before the first
// write. A single transfer also checks at execution, once mounts are resolved.
func CheckTransferPaths(src, dst string) error {
	srcStorage, srcPath, err := op.GetStorageAndActualPath(src)
	if err != nil {
		return err
	}
	checker, ok := srcStorage.(driver.TransferChecker)
	if !ok {
		return nil
	}
	dstStorage, dstPath, err := op.GetStorageAndActualPath(dst)
	if err != nil {
		return err
	}
	return checker.CheckTransfer(srcPath, dstStorage, dstPath)
}

// TransferTo targets an exact path synchronously. A copy-then-rename would
// overwrite an unrelated file at the destination with the source's old name.
func TransferTo(ctx context.Context, src, dst string, moving bool) error {
	kind := copy
	dir, name := stdpath.Dir(dst), stdpath.Base(dst)
	if moving {
		if stdpath.Dir(src) == dir {
			return Rename(ctx, src, name)
		}
		kind = move
	}
	if name == stdpath.Base(src) {
		name = ""
	}
	_, err := transferNamed(context.WithValue(ctx, conf.NoTaskKey, struct{}{}), kind, src, dir, name)
	return err
}

func transferNamed(ctx context.Context, taskType taskType, srcObjPath, dstDirPath, dstName string, skipHook ...bool) (task.TaskExtensionInfo, error) {
	srcStorage, srcObjActualPath, err := op.GetStorageAndActualPath(srcObjPath)
	if err != nil {
		return nil, errors.WithMessage(err, "failed get src storage")
	}
	dstStorage, dstDirActualPath, err := op.GetStorageAndActualPath(dstDirPath)
	if err != nil {
		return nil, errors.WithMessage(err, "failed get dst storage")
	}

	if (taskType == move || taskType == moveMerge) && srcObjActualPath == "/" {
		return nil, errors.New("move root folder is not allowed")
	}
	sameStorage := srcStorage.GetStorage() == dstStorage.GetStorage()
	nativeCopy := taskType == copy
	nativeMove := taskType == move
	if sameStorage && utils.IsSubPath(srcObjActualPath, dstDirActualPath) {
		return nil, errors.New("destination is inside the source")
	}
	if taskType == merge || taskType == moveMerge {
		dstPath := stdpath.Join(dstDirActualPath, stdpath.Base(srcObjActualPath))
		if sameStorage && dstPath == srcObjActualPath {
			return nil, errors.New("merge in place")
		}
		target, err := op.Get(ctx, dstStorage, dstPath)
		if err != nil && !errs.IsObjectNotFound(err) {
			return nil, errors.WithMessagef(err, "failed to check merge destination [%s]", dstPath)
		}
		if target != nil {
			src, err := op.Get(ctx, srcStorage, srcObjActualPath)
			if err != nil {
				return nil, err
			}
			if !target.IsDir() || !src.IsDir() {
				return nil, nil
			}
		} else if taskType == merge {
			nativeCopy = true
		} else {
			nativeMove = true
		}
	}
	// Native operations accept a directory and preserve the original name.
	if sameStorage && dstName == "" && (nativeCopy || nativeMove) {
		if utils.IsBool(skipHook...) {
			ctx = context.WithValue(ctx, conf.SkipHookKey, struct{}{})
		}
		if nativeCopy {
			err = op.Copy(ctx, srcStorage, srcObjActualPath, dstDirActualPath)
			if !errors.Is(err, errs.NotImplement) && !errors.Is(err, errs.NotSupport) {
				return nil, err
			}
		} else {
			err = op.Move(ctx, srcStorage, srcObjActualPath, dstDirActualPath)
			if !errors.Is(err, errs.NotImplement) && !errors.Is(err, errs.NotSupport) {
				return nil, err
			}
		}
	}

	// Stream transfers across storages or when a native operation can't be used.
	t := &FileTransferTask{
		TaskData: TaskData{
			SrcStorage:    srcStorage,
			DstStorage:    dstStorage,
			SrcActualPath: srcObjActualPath,
			DstActualPath: dstDirActualPath,
			SrcStorageMp:  srcStorage.GetStorage().MountPath,
			DstStorageMp:  dstStorage.GetStorage().MountPath,
		},
		TaskType: taskType,
		dstName:  dstName,
	}

	t.startTransferGroup()
	if ctx.Value(conf.NoTaskKey) != nil {
		var callback func(nextTask *FileTransferTask) error
		hasSuccess := false
		callback = func(nextTask *FileTransferTask) error {
			nextTask.Base.SetCtx(ctx)
			err := nextTask.RunWithNextTaskCallback(callback)
			if err == nil {
				hasSuccess = true
			}
			return err
		}
		t.Base.SetCtx(ctx)
		err = t.RunWithNextTaskCallback(callback)
		if err == nil {
			hasSuccess = true
		}
		if err != nil && t.moveSource != nil {
			t.moveSource.Fail()
		}
		task_group.TransferCoordinator.Done(context.WithoutCancel(ctx), t.groupID, hasSuccess)
		return nil, err
	}

	t.Creator, _ = ctx.Value(conf.UserKey).(*model.User)
	t.ApiUrl = conf.GetApiUrl(ctx)
	if taskType == copy || taskType == merge {
		CopyTaskManager.Add(t)
	} else {
		MoveTaskManager.Add(t)
	}
	return t, nil
}

func (t *FileTransferTask) RunWithNextTaskCallback(f func(nextTask *FileTransferTask) error) error {
	t.Status = "getting src object"
	srcObj, err := op.Get(t.Ctx(), t.SrcStorage, t.SrcActualPath)
	if err != nil {
		return errors.WithMessagef(err, "failed get src [%s] file", t.SrcActualPath)
	}

	name := srcObj.GetName()
	if t.dstName != "" {
		name = t.dstName
	}
	dstActualPath := stdpath.Join(t.DstActualPath, name)
	if err := op.CheckTransfer(t.SrcStorage, t.SrcActualPath, t.DstStorage, dstActualPath); err != nil {
		return err
	}
	if srcObj.IsDir() {
		t.Status = "src object is dir, listing objs"
		objs, err := op.List(t.Ctx(), t.SrcStorage, t.SrcActualPath, model.ListArgs{})
		if err != nil {
			return errors.WithMessagef(err, "failed list src [%s] objs", t.SrcActualPath)
		}
		if err := op.MakeDir(t.Ctx(), t.DstStorage, dstActualPath); err != nil {
			return errors.WithMessagef(err, "failed to make destination directory [%s]", dstActualPath)
		}
		task_group.TransferCoordinator.AppendPayload(t.groupID, task_group.DstPathToHook(dstActualPath))

		existingDirs := make(map[string]bool)
		if t.TaskType == merge || t.TaskType == moveMerge {
			dstObjs, err := op.List(t.Ctx(), t.DstStorage, dstActualPath, model.ListArgs{})
			if err != nil {
				return errors.WithMessagef(err, "failed list dst [%s] objs", dstActualPath)
			}
			for _, obj := range dstObjs {
				if err := t.Ctx().Err(); err != nil {
					return err
				}
				existingDirs[obj.GetName()] = obj.IsDir()
			}
		}

		sameStorage := t.SrcStorage.GetStorage() == t.DstStorage.GetStorage()
		for _, obj := range objs {
			if err := t.Ctx().Err(); err != nil {
				return err
			}

			childSrcPath := stdpath.Join(t.SrcActualPath, obj.GetName())
			dstIsDir, exists := existingDirs[obj.GetName()]
			if exists && !(dstIsDir && obj.IsDir()) {
				if t.moveSource != nil {
					t.moveSource.RecordSkipped(childSrcPath)
				}
				continue
			}
			if t.TaskType == moveMerge && sameStorage && !exists {
				err := op.Move(context.WithValue(t.Ctx(), conf.SkipHookKey, struct{}{}), t.SrcStorage, childSrcPath, dstActualPath)
				if err == nil {
					continue
				}
				if !errors.Is(err, errs.NotImplement) && !errors.Is(err, errs.NotSupport) {
					return err
				}
			}

			err = f(&FileTransferTask{
				TaskType: t.TaskType,
				TaskData: TaskData{
					TaskExtension: task.TaskExtension{
						Creator: t.Creator,
						ApiUrl:  t.ApiUrl,
					},
					SrcStorage:    t.SrcStorage,
					DstStorage:    t.DstStorage,
					SrcActualPath: childSrcPath,
					DstActualPath: dstActualPath,
					SrcStorageMp:  t.SrcStorageMp,
					DstStorageMp:  t.DstStorageMp,
				},
				groupID:    t.groupID,
				moveSource: t.moveSource,
			})
			if err != nil {
				return err
			}
		}
		t.Status = fmt.Sprintf("src object is dir, added all %s tasks of objs", t.TaskType)
		if t.moveSource != nil {
			t.moveSource.Record(t.SrcActualPath, dstActualPath, srcObj)
		}
		return nil
	}

	t.Status = "getting src object link"
	link, srcObj, err := op.Link(t.Ctx(), t.SrcStorage, t.SrcActualPath, model.LinkArgs{})
	if err != nil {
		return errors.WithMessagef(err, "failed get [%s] link", t.SrcActualPath)
	}
	if t.dstName != "" {
		srcObj = &model.ObjWrapName{Obj: srcObj, Name: t.dstName}
	}
	// any link provided is seekable
	ss, err := stream.NewSeekableStream(&stream.FileStream{
		Obj: srcObj,
		Ctx: t.Ctx(),
	}, link)
	if err != nil {
		_ = link.Close()
		return errors.WithMessagef(err, "failed get [%s] stream", t.SrcActualPath)
	}
	t.SetTotalBytes(ss.GetSize())
	t.Status = "uploading"
	err = op.Put(context.WithValue(t.Ctx(), conf.SkipHookKey, struct{}{}), t.DstStorage, t.DstActualPath, ss, t.SetProgress)
	if err == nil && t.moveSource != nil {
		t.moveSource.Record(t.SrcActualPath, stdpath.Join(t.DstActualPath, ss.GetName()), srcObj)
	}
	return err
}

var (
	CopyTaskManager *tache.Manager[*FileTransferTask]
	MoveTaskManager *tache.Manager[*FileTransferTask]
)
