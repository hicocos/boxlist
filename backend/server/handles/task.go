package handles

import (
	"math"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/task"

	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/offline_download/tool"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/OpenListTeam/tache"
	"github.com/gin-gonic/gin"
)

type TaskInfo struct {
	Removal     *fs.RemoveDetails `json:"removal,omitempty"`
	CanRetry    bool              `json:"can_retry"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Creator     string            `json:"creator"`
	CreatorRole int               `json:"creator_role"`
	State       tache.State       `json:"state"`
	Status      string            `json:"status"`
	Progress    float64           `json:"progress"`
	StartTime   *time.Time        `json:"start_time"`
	EndTime     *time.Time        `json:"end_time"`
	TotalBytes  int64             `json:"total_bytes"`
	Error       string            `json:"error"`
}

func canRetryTask(t task.TaskExtensionInfo) bool {
	switch t.(type) {
	case *fs.RemoveTask, *fs.UploadTask:
		// Deletions can't be replayed and an upload's request stream is closed.
		return false
	}
	state := t.GetState()
	return state == tache.StateFailed || (state == tache.StateCanceled && conf.Conf.Tasks.AllowRetryCanceled)
}

func getTaskInfo[T task.TaskExtensionInfo](source T) TaskInfo {
	var task task.TaskExtensionInfo = source
	var removal *fs.RemoveDetails
	if t, ok := task.(*fs.RemoveTask); ok {
		snapshot := t.Snapshot()
		task = snapshot
		removal = &snapshot.Details
	}
	errMsg := ""
	if err := task.GetErr(); err != nil {
		errMsg = err.Error()
	}
	state := task.GetState()
	progress := task.GetProgress()
	// Some drivers finish a move without reporting intermediate byte counts.
	if state == tache.StateSucceeded {
		progress = 100
	} else if math.IsNaN(progress) || math.IsInf(progress, 0) {
		progress = 0
	}
	creatorName := ""
	creatorRole := -1
	if creator := task.GetCreator(); creator != nil {
		creatorName = creator.Username
		creatorRole = creator.Role
	}
	return TaskInfo{
		Removal:     removal,
		CanRetry:    canRetryTask(task),
		ID:          task.GetID(),
		Name:        task.GetName(),
		Creator:     creatorName,
		CreatorRole: creatorRole,
		State:       state,
		Status:      task.GetStatus(),
		Progress:    min(100, max(0, progress)),
		StartTime:   task.GetStartTime(),
		EndTime:     task.GetEndTime(),
		TotalBytes:  task.GetTotalBytes(),
		Error:       errMsg,
	}
}

func getTaskInfos[T task.TaskExtensionInfo](tasks []T) []TaskInfo {
	return utils.MustSliceConvert(tasks, getTaskInfo[T])
}

func argsContains[T comparable](v T, slice ...T) bool {
	return utils.SliceContains(slice, v)
}

func getUserInfo(c *gin.Context) (bool, uint, bool) {
	if user, ok := c.Request.Context().Value(conf.UserKey).(*model.User); ok {
		return user.IsAdmin(), user.ID, true
	} else {
		return false, 0, false
	}
}

func taskVisibleTo(t task.TaskExtensionInfo, isAdmin bool, uid uint) bool {
	owner := t.GetCreator()
	return isAdmin || (owner != nil && uid == owner.ID)
}

func getTargetedHandler[T task.TaskExtensionInfo](manager task.Manager[T], callback func(c *gin.Context, task T)) gin.HandlerFunc {
	return func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		t, ok := manager.GetByID(c.Query("tid"))
		if !ok || !taskVisibleTo(t, isAdmin, uid) {
			// to avoid an attacker using error messages to guess valid TID, return a 404 rather than a 403
			common.ErrorStrResp(c, "task not found", 404)
			return
		}
		callback(c, t)
	}
}

func getBatchHandler[T task.TaskExtensionInfo](manager task.Manager[T], callback func(task T) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		var tids []string
		if err := c.ShouldBind(&tids); err != nil {
			common.ErrorStrResp(c, "invalid request format", 400)
			return
		}
		retErrs := make(map[string]string)
		for _, tid := range tids {
			t, ok := manager.GetByID(tid)
			if !ok || !taskVisibleTo(t, isAdmin, uid) {
				retErrs[tid] = "task not found"
				continue
			}
			if msg := callback(t); msg != "" {
				retErrs[tid] = msg
			}
		}
		common.SuccessResp(c, retErrs)
	}
}

func taskHistoryRoutes[T task.TaskExtensionInfo](g *gin.RouterGroup, manager task.Manager[T]) {
	g.POST("/delete", getTargetedHandler(manager, func(c *gin.Context, t T) {
		if msg := removeTaskRecord(manager, t); msg != "" {
			common.ErrorStrResp(c, msg, 409)
			return
		}
		common.SuccessResp(c)
	}))
	g.GET("/undone", func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		common.SuccessResp(c, getTaskInfos(manager.GetByCondition(func(task T) bool {
			// avoid directly passing the user object into the function to reduce closure size
			return taskVisibleTo(task, isAdmin, uid) &&
				argsContains(task.GetState(), tache.StatePending, tache.StateRunning, tache.StateCanceling,
					tache.StateErrored, tache.StateFailing, tache.StateWaitingRetry, tache.StateBeforeRetry)
		})))
	})
	g.GET("/done", func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		common.SuccessResp(c, getTaskInfos(manager.GetByCondition(func(task T) bool {
			return taskVisibleTo(task, isAdmin, uid) &&
				argsContains(task.GetState(), tache.StateCanceled, tache.StateFailed, tache.StateSucceeded)
		})))
	})
	g.POST("/info", getTargetedHandler(manager, func(c *gin.Context, task T) {
		common.SuccessResp(c, getTaskInfo(task))
	}))
	g.POST("/cancel", getTargetedHandler(manager, func(c *gin.Context, task T) {
		manager.Cancel(task.GetID())
		common.SuccessResp(c)
	}))
	g.POST("/cancel_some", getBatchHandler(manager, func(task T) string {
		manager.Cancel(task.GetID())
		return ""
	}))
	g.POST("/clear_done", func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		manager.RemoveByCondition(func(task T) bool {
			return taskVisibleTo(task, isAdmin, uid) &&
				argsContains(task.GetState(), tache.StateCanceled, tache.StateFailed, tache.StateSucceeded)
		})
		common.SuccessResp(c)
	})
	g.POST("/clear_succeeded", func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		manager.RemoveByCondition(func(task T) bool {
			return taskVisibleTo(task, isAdmin, uid) && task.GetState() == tache.StateSucceeded
		})
		common.SuccessResp(c)
	})
}

func removeTaskRecord[T task.TaskExtensionInfo](manager task.Manager[T], t T) string {
	if !argsContains(t.GetState(), tache.StateCanceled, tache.StateFailed, tache.StateSucceeded) {
		return "cancel the running task before removing its record"
	}
	manager.Remove(t.GetID())
	return ""
}

func taskRoute[T task.TaskExtensionInfo](g *gin.RouterGroup, manager task.Manager[T]) {
	taskHistoryRoutes(g, manager)
	g.POST("/delete_some", getBatchHandler(manager, func(task T) string {
		return removeTaskRecord(manager, task)
	}))
	retry := func(task T) string {
		if !canRetryTask(task) {
			return "task cannot be retried in its current state"
		}
		manager.Retry(task.GetID())
		return ""
	}
	g.POST("/retry", getTargetedHandler(manager, func(c *gin.Context, task T) {
		if msg := retry(task); msg != "" {
			common.ErrorStrResp(c, msg, 409)
			return
		}
		common.SuccessResp(c)
	}))
	g.POST("/retry_some", getBatchHandler(manager, retry))
	g.POST("/retry_failed", func(c *gin.Context) {
		isAdmin, uid, ok := getUserInfo(c)
		if !ok {
			// if there is no bug, here is unreachable
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		tasks := manager.GetByCondition(func(task T) bool {
			return taskVisibleTo(task, isAdmin, uid) && task.GetState() == tache.StateFailed
		})
		for _, t := range tasks {
			retry(t)
		}
		common.SuccessResp(c)
	})
}

func SetupTaskRoute(g *gin.RouterGroup) {
	// Retrying a stale path could delete newly uploaded files.
	taskHistoryRoutes(g.Group("/remove"), fs.RemoveTaskManager)
	taskRoute(g.Group("/upload"), fs.UploadTaskManager)
	taskRoute(g.Group("/copy"), fs.CopyTaskManager)
	taskRoute(g.Group("/move"), fs.MoveTaskManager)
	taskRoute(g.Group("/offline_download"), tool.DownloadTaskManager)
	taskRoute(g.Group("/offline_download_transfer"), tool.TransferTaskManager)
	taskRoute(g.Group("/decompress"), fs.ArchiveDownloadTaskManager)
	taskRoute(g.Group("/decompress_upload"), fs.ArchiveContentUploadTaskManager)
}
