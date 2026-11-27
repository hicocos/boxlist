package meilisearch

import (
	"context"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

type QueuedTask struct {
	Parent    string
	Objs      []model.Obj
	Depth     int
	EnqueueAt time.Time
}

// A directory keeps its latest filesystem listing until the next update pass.
type TaskQueueManager struct {
	queue  map[string]*QueuedTask
	mu     sync.Mutex
	worker chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	m      *Meilisearch
}

func NewTaskQueueManager(m *Meilisearch) *TaskQueueManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &TaskQueueManager{
		queue:  make(map[string]*QueuedTask),
		worker: make(chan struct{}, 1),
		ctx:    ctx,
		cancel: cancel,
		m:      m,
	}
}

func calculateDepth(path string) int {
	if path == "/" {
		return 0
	}
	return strings.Count(strings.Trim(path, "/"), "/") + 1
}

func (q *TaskQueueManager) Enqueue(parent string, objs []model.Obj) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.queue[parent] = &QueuedTask{
		Parent:    parent,
		Objs:      objs,
		Depth:     calculateDepth(parent),
		EnqueueAt: time.Now(),
	}
}

func (q *TaskQueueManager) Start() {
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				_ = q.drain(q.ctx, "", nil)
			case <-q.ctx.Done():
				return
			}
		}
	}()
}

func (q *TaskQueueManager) Stop() {
	q.cancel()
	q.wg.Wait()
}

// A normal pass applies all pending listings. Before replacing a subtree, discard
// listings inside it, finish older ancestor updates first, and leave siblings queued.
// Holding the worker through reset also waits for any already-submitted writes.
func (q *TaskQueueManager) drain(ctx context.Context, subtree string, reset func() error) error {
	select {
	case q.worker <- struct{}{}:
		defer func() { <-q.worker }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	var tasks []*QueuedTask
	for parent, task := range q.queue {
		switch {
		case subtree == "":
			tasks = append(tasks, task)
		case utils.IsSubPath(subtree, parent):
			// The directory's new index supersedes this listing.
		case utils.IsSubPath(parent, subtree):
			tasks = append(tasks, task)
		default:
			continue
		}
		delete(q.queue, parent)
	}
	q.mu.Unlock()
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].Depth != tasks[j].Depth {
			return tasks[i].Depth < tasks[j].Depth
		}
		return tasks[i].EnqueueAt.Before(tasks[j].EnqueueAt)
	})
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := q.executeTask(ctx, task, subtree); err != nil {
			log.Errorf("update Meilisearch directory %s: %v", task.Parent, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reset != nil {
		return reset()
	}
	return nil
}

func (q *TaskQueueManager) executeTask(ctx context.Context, task *QueuedTask, subtree string) error {
	nodes, err := q.m.Get(ctx, task.Parent)
	if err != nil {
		return err
	}
	old := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		old[node.Name] = true
	}
	var add []model.SearchNode
	for _, obj := range task.Objs {
		name := obj.GetName()
		if !old[name] {
			add = append(add, model.SearchNode{
				Parent: task.Parent, Name: name, IsDir: obj.IsDir(), Size: obj.GetSize(),
			})
		}
		delete(old, name)
	}
	var remove []string
	for name := range old {
		p := path.Join(task.Parent, name)
		// An older ancestor listing must not remove the branch currently
		// being rebuilt, including sibling directories beneath that branch.
		if !op.HasStorage(p) && (subtree == "" || !utils.IsSubPath(p, subtree)) {
			remove = append(remove, p)
		}
	}
	if err := q.m.deletePaths(ctx, remove); err != nil {
		return err
	}
	return q.m.BatchIndex(ctx, add)
}
