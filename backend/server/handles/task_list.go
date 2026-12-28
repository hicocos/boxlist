package handles

import (
	"cmp"
	"regexp"
	"slices"

	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/task"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/OpenListTeam/tache"
	"github.com/gin-gonic/gin"
)

type taskListQuery struct {
	model.PageReq
	OrderBy string `form:"order_by" binding:"oneof=name creator state progress"`
	Reverse bool   `form:"reverse"`
	Filter  string `form:"filter"`
	Mine    bool   `form:"mine"`
	Select  string `form:"select" binding:"omitempty,oneof=all failed succeeded"`
}

type taskPage struct {
	Content   []TaskInfo `json:"content"`
	Total     int        `json:"total"`
	Page      int        `json:"page"`
	DoneTotal int        `json:"done_total"`
	Failed    int        `json:"failed"`
	Succeeded int        `json:"succeeded"`
}

func taskFinished(state tache.State) bool {
	return state == tache.StateCanceled || state == tache.StateFailed || state == tache.StateSucceeded
}

func taskPriority(state tache.State) float64 {
	switch state {
	case tache.StateRunning:
		return 0
	case tache.StatePending, tache.StateWaitingRetry, tache.StateBeforeRetry:
		return 1
	default:
		return 2
	}
}

func taskListHandler[T task.TaskExtensionInfo](manager task.Manager[T], done bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, uid, ok := getUserInfo(c)
		if !ok {
			common.ErrorStrResp(c, "user invalid", 401)
			return
		}
		// Existing clients without pagination expect a plain array.
		params := c.Request.URL.Query()
		if !params.Has("page") && !params.Has("per_page") && !params.Has("select") {
			common.SuccessResp(c, getTaskInfos(manager.GetByCondition(func(t T) bool {
				return taskVisibleTo(t, admin, uid) && taskFinished(t.GetState()) == done
			})))
			return
		}
		q := taskListQuery{PageReq: model.PageReq{Page: 1, PerPage: 20}, OrderBy: "name"}
		if err := c.ShouldBindQuery(&q); err != nil || q.Page < 1 || q.PerPage < 1 || q.PerPage > 100 {
			common.ErrorStrResp(c, "invalid task list query", 400)
			return
		}
		var filter *regexp.Regexp
		if q.Filter != "" {
			var err error
			filter, err = regexp.Compile(q.Filter)
			if err != nil {
				common.ErrorStrResp(c, "invalid task filter", 422)
				return
			}
		}

		var result taskPage
		matches := manager.GetByCondition(func(t T) bool {
			if !taskVisibleTo(t, admin, uid) {
				return false
			}
			state := t.GetState()
			finished := taskFinished(state)
			// Track completions outside the visible page and current filter.
			if finished {
				result.DoneTotal++
			}
			if finished != done || (q.Mine && !taskVisibleTo(t, false, uid)) || (filter != nil && !filter.MatchString(t.GetName())) {
				return false
			}
			if state == tache.StateFailed && canRetryTask(t) {
				result.Failed++
			}
			if state == tache.StateSucceeded {
				result.Succeeded++
			}
			return true
		})
		if q.Select != "" {
			// Only explicit bulk actions need an ID snapshot across pages.
			ids := make(map[string]bool)
			for _, t := range matches {
				retry := canRetryTask(t)
				if q.Select == "failed" && (t.GetState() != tache.StateFailed || !retry) {
					continue
				}
				if q.Select == "succeeded" && t.GetState() != tache.StateSucceeded {
					continue
				}
				ids[t.GetID()] = retry
			}
			common.SuccessResp(c, ids)
			return
		}
		result.Total = len(matches)
		// Clamp before calculating the offset, including when the last page disappears.
		result.Page = min(q.Page, 1+max(result.Total-1, 0)/q.PerPage)
		start := (result.Page - 1) * q.PerPage
		end := min(start+q.PerPage, result.Total)
		result.Content = sortedTaskPage(matches, q, done, start, end)
		common.SuccessResp(c, result)
	}
}

// Capture sort keys once, especially progress which can change while sorting.
// Do not build full task details (status, errors, times) for off-page rows.
func sortedTaskPage[T task.TaskExtensionInfo](tasks []T, q taskListQuery, done bool, start, end int) []TaskInfo {
	type row struct {
		task   T
		number float64
		text   string
	}
	rows := make([]row, len(tasks))
	for i, t := range tasks {
		r := &rows[i]
		r.task = t
		switch q.OrderBy {
		case "name":
			r.text = t.GetName()
			if !done && !q.Reverse {
				r.number = taskPriority(t.GetState())
			}
		case "creator":
			if creator := t.GetCreator(); creator != nil {
				r.text = creator.Username
			}
		case "state":
			r.number = float64(t.GetState())
		case "progress":
			var source task.TaskExtensionInfo = t
			if removal, ok := source.(*fs.RemoveTask); ok {
				source = removal.Snapshot()
			}
			r.number = -taskProgress(source.GetState(), source.GetProgress())
		}
	}
	slices.SortFunc(rows, func(a, b row) int {
		order := cmp.Compare(a.number, b.number)
		if order == 0 {
			order = cmp.Compare(a.text, b.text)
		}
		if order == 0 {
			order = cmp.Compare(a.task.GetID(), b.task.GetID())
		}
		if q.Reverse {
			return -order
		}
		return order
	})
	content := make([]TaskInfo, 0, end-start)
	for _, r := range rows[start:end] {
		content = append(content, getTaskInfo(r.task))
	}
	return content
}
