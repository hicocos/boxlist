package fs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/task"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/OpenListTeam/tache"
)

var RemoveTaskManager *tache.Manager[*RemoveTask]

type RemoveDetails struct {
	driver.RemoveProgress
	Dir      string `json:"dir"`
	Selected int    `json:"selected"`
}

type removeRecord struct {
	task.TaskExtension
	Details RemoveDetails `json:"removal"`
	Item    string        `json:"item,omitempty"`
	Error   string        `json:"error,omitempty"`
}

type RemoveTask struct {
	removeRecord
	mu sync.Mutex

	// Executable targets are intentionally not part of task history.
	names     []string
	fullDir   string
	mount     string
	storageID uint
	modified  time.Time
}

func CheckRemoveTargets(user *model.User, dir string, names []string) error {
	virtual := op.GetStorageVirtualFilesByPath(dir)
	mounts := make(map[string]bool, len(virtual))
	for _, v := range virtual {
		mounts[v.GetName()] = true
	}
	for _, name := range names {
		if mounts[name] {
			return fmt.Errorf("cannot remove a mount point: %s", name)
		}
		target := path.Join(dir, name)
		meta, err := op.GetNearestMeta(target)
		if err != nil && !errors.Is(err, errs.MetaNotFound) {
			return err
		}
		if !common.CanWrite(user, meta, target) {
			return errs.PermissionDenied
		}
		if err := common.CheckDescendantAccess(user, target, common.CanWrite); err != nil {
			return err
		}
	}
	return nil
}

func RemoveAsTask(ctx context.Context, dir, fullDir string, names []string) (*RemoveTask, error) {
	user := ctx.Value(conf.UserKey).(*model.User)
	if user.IsGuest() {
		return nil, errs.PermissionDenied
	}
	if err := CheckRemoveTargets(user, fullDir, names); err != nil {
		return nil, err
	}
	storage, _, err := op.GetStorageAndActualPath(fullDir)
	if err != nil {
		return nil, err
	}
	cfg := storage.GetStorage()
	t := &RemoveTask{
		names: names, fullDir: fullDir, mount: cfg.MountPath, storageID: cfg.ID, modified: cfg.Modified,
	}
	t.Creator = &model.User{ID: user.ID, Username: user.Username, Role: user.Role}
	t.Details = RemoveDetails{Dir: utils.FixAndCleanPath(dir), Selected: len(names)}
	if len(names) == 1 {
		t.Item = names[0]
	}
	t.ApiUrl = conf.GetApiUrl(ctx)
	RemoveTaskManager.Add(t)
	return t, nil
}

func (t *RemoveTask) Run() error {
	t.mu.Lock()
	t.SetStartTime(time.Now())
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.SetEndTime(time.Now())
		t.names = nil
		t.mu.Unlock()
	}()
	ctx := t.Ctx()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Permissions and mount bindings may have changed while waiting for a worker.
	user, err := op.GetUserById(t.Creator.ID)
	if err != nil {
		return err
	}
	dir, err := user.JoinPath(t.Details.Dir)
	if err != nil || dir != t.fullDir || user.Disabled || !user.CanRemove() {
		return errs.PermissionDenied
	}
	meta, err := op.GetNearestMeta(dir)
	if err != nil && !errors.Is(err, errs.MetaNotFound) {
		return err
	}
	if !common.CanWrite(user, meta, dir) {
		return errs.PermissionDenied
	}
	if err := CheckRemoveTargets(user, dir, t.names); err != nil {
		return err
	}
	storage, err := op.GetStorageByMountPath(t.mount)
	if err != nil {
		return err
	}
	cfg := storage.GetStorage()
	mount, err := op.GetStorageVirtualMountPath(dir)
	if err != nil || cfg.ID != t.storageID || !cfg.Modified.Equal(t.modified) || mount != utils.GetActualMountPath(t.mount) {
		return errors.New("storage changed while deletion was queued")
	}
	actual := utils.FixAndCleanPath(strings.TrimPrefix(dir, mount))
	ctx = context.WithValue(ctx, conf.UserKey, user)
	lastCheckpoint := time.Now()
	return op.RemoveBatch(ctx, storage, actual, t.names, func(p driver.RemoveProgress) {
		t.mu.Lock()
		t.Details.RemoveProgress = p
		if time.Since(lastCheckpoint) >= 2*time.Second {
			t.Persist()
			lastCheckpoint = time.Now()
		}
		t.mu.Unlock()
	})
}

func (t *RemoveTask) GetName() string {
	return path.Join(t.Details.Dir, t.Item)
}

func (t *RemoveTask) GetStatus() string {
	if t.Details.Scanning {
		return "scanning"
	}
	return fmt.Sprintf("%d/%d deleted, %d failed", t.Details.Deleted, t.Details.Total, t.Details.Failed)
}

func (t *RemoveTask) GetProgress() float64 {
	if t.State == tache.StateSucceeded {
		return 100
	}
	if t.Details.Scanning || t.Details.Total == 0 {
		return 0
	}
	return 100 * float64(t.Details.Deleted) / float64(t.Details.Total)
}

// Task workers, cancellation, API reads and the history writer run concurrently.
func (t *RemoveTask) Snapshot() *RemoveTask {
	t.mu.Lock()
	defer t.mu.Unlock()
	return &RemoveTask{removeRecord: t.removeRecord}
}

func (t *RemoveTask) GetState() tache.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.State
}

func (t *RemoveTask) SetState(state tache.State) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if state == tache.StateCanceled {
		t.names = nil
	}
	t.Base.SetState(state)
}

func (t *RemoveTask) SetErr(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.Error = err.Error()
	} else {
		t.Error = ""
	}
	t.Base.SetErr(err)
}

func (t *RemoveTask) Cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Base.Cancel()
}

func (t *RemoveTask) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.Snapshot().removeRecord)
}

func (t *RemoveTask) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &t.removeRecord); err != nil {
		return err
	}
	if t.Creator == nil || t.ID == "" {
		return errors.New("invalid deletion history record")
	}
	// Never replay a destructive selection after a restart. A path could now
	// contain different data. Keep the last checkpoint visible to its owner.
	switch t.State {
	case tache.StateFailed, tache.StateCanceled, tache.StateSucceeded:
	case tache.StateCanceling:
		t.State = tache.StateCanceled
	default:
		t.State = tache.StateFailed
		t.Error = "Server restarted during deletion. Refresh and reselect remaining items."
		t.SetEndTime(time.Now())
	}
	if t.Error != "" {
		t.Base.SetErr(errors.New(t.Error))
	}
	return nil
}
