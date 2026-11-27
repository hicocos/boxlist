package meilisearch

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/search/searcher"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/meilisearch/meilisearch-go"
)

type searchDocument struct {
	// Document id, hash of the file path,
	// can be used for filtering a file exactly(case-sensitively).
	ID string `json:"id"`
	// Hash of parent, can be used for filtering direct children.
	ParentHash string `json:"parent_hash"`
	// One-by-one hash of parent paths (path hierarchy).
	// eg: A file's parent is '/home/a/b',
	// its parent paths are '/home/a/b', '/home/a', '/home', '/'.
	// Can be used for filtering all descendants exactly.
	// Storing path hashes instead of plaintext paths benefits disk usage and case-sensitive filter.
	ParentPathHashes []string `json:"parent_path_hashes"`
	model.SearchNode
}

type Meilisearch struct {
	Client               meilisearch.ServiceManager
	IndexUid             string
	FilterableAttributes []string
	SearchableAttributes []string
	taskQueue            *TaskQueueManager
}

func (m *Meilisearch) Config() searcher.Config {
	return config
}

func (m *Meilisearch) Count(ctx context.Context) (uint64, error) {
	// Meilisearch 1.14 can retain the previous stats count after clearing
	// an index. The document endpoint reports the current listing total.
	var page meilisearch.DocumentsResult
	query := &meilisearch.DocumentsQuery{Limit: 1, Fields: []string{"id"}}
	if err := m.Client.Index(m.IndexUid).GetDocumentsWithContext(ctx, query, &page); err != nil {
		return 0, err
	}
	return uint64(page.Total), nil
}

func (m *Meilisearch) Search(ctx context.Context, req model.SearchReq) ([]model.SearchNode, int64, error) {
	mReq := &meilisearch.SearchRequest{
		AttributesToSearchOn: m.SearchableAttributes,
		Page:                 int64(req.Page),
		HitsPerPage:          int64(req.PerPage),
	}
	var filters []string
	if req.Scope != 0 {
		filters = append(filters, fmt.Sprintf("is_dir = %v", req.Scope == 1))
	}
	if req.Parent != "" && req.Parent != "/" {
		// use parent_path_hashes to filter descendants
		parentHash := hashPath(req.Parent)
		filters = append(filters, fmt.Sprintf("parent_path_hashes = '%s'", parentHash))
	}
	if len(filters) > 0 {
		mReq.Filter = strings.Join(filters, " AND ")
	}

	search, err := m.Client.Index(m.IndexUid).SearchWithContext(ctx, req.Keywords, mReq)
	if err != nil {
		return nil, 0, err
	}
	nodes, err := utils.SliceConvert(search.Hits, func(src any) (model.SearchNode, error) {
		srcMap := src.(map[string]any)
		return model.SearchNode{
			Parent: srcMap["parent"].(string),
			Name:   srcMap["name"].(string),
			IsDir:  srcMap["is_dir"].(bool),
			Size:   int64(srcMap["size"].(float64)),
		}, nil
	})
	if err != nil {
		return nil, 0, err
	}
	return nodes, search.TotalHits, nil
}

func (m *Meilisearch) Index(ctx context.Context, node model.SearchNode) error {
	return m.BatchIndex(ctx, []model.SearchNode{node})
}

func (m *Meilisearch) BatchIndex(ctx context.Context, nodes []model.SearchNode) error {
	if len(nodes) == 0 {
		return nil
	}
	documents := make([]searchDocument, 0, len(nodes))
	for _, node := range nodes {
		var hashes []string
		for _, parent := range utils.GetPathHierarchy(node.Parent) {
			hashes = append(hashes, hashPath(parent))
		}
		documents = append(documents, searchDocument{
			ID:               hashPath(path.Join(node.Parent, node.Name)),
			ParentHash:       hashPath(node.Parent),
			ParentPathHashes: hashes,
			SearchNode:       node,
		})
	}
	// Large driver listings can exceed the server's document payload limit.
	index := m.Client.Index(m.IndexUid)
	for chunk := range slices.Chunk(documents, 10000) {
		task, err := index.AddDocumentsWithContext(ctx, chunk)
		if err != nil {
			return err
		}
		if err := m.waitForTask(ctx, task); err != nil {
			return err
		}
	}
	return nil
}

func (m *Meilisearch) waitForTask(ctx context.Context, info *meilisearch.TaskInfo) error {
	task, err := m.Client.WaitForTaskWithContext(ctx, info.TaskUID, 100*time.Millisecond)
	if err != nil {
		return err
	}
	if task.Status != meilisearch.TaskStatusSucceeded {
		return fmt.Errorf("Meilisearch task %d %s: %s", info.TaskUID, task.Status, task.Error.Message)
	}
	return nil
}

func (m *Meilisearch) getDocumentsByParent(ctx context.Context, parent string) ([]*searchDocument, error) {
	var result meilisearch.DocumentsResult
	query := &meilisearch.DocumentsQuery{
		Limit:  int64(model.MaxInt),
		Filter: fmt.Sprintf("parent_hash = '%s'", hashPath(utils.FixAndCleanPath(parent))),
	}
	err := m.Client.Index(m.IndexUid).GetDocumentsWithContext(ctx, query, &result)
	if err != nil {
		return nil, err
	}
	return utils.SliceConvert(result.Results, func(src map[string]any) (*searchDocument, error) {
		return buildSearchDocumentFromResults(src), nil
	})
}

func (m *Meilisearch) Get(ctx context.Context, parent string) ([]model.SearchNode, error) {
	result, err := m.getDocumentsByParent(ctx, parent)
	if err != nil {
		return nil, err
	}
	return utils.SliceConvert(result, func(src *searchDocument) (model.SearchNode, error) {
		return src.SearchNode, nil
	})
}

func (m *Meilisearch) Del(ctx context.Context, prefix string) error {
	prefix = utils.FixAndCleanPath(prefix)
	reset := func() error {
		if prefix == "/" {
			task, err := m.Client.Index(m.IndexUid).DeleteAllDocumentsWithContext(ctx)
			if err != nil {
				return err
			}
			return m.waitForTask(ctx, task)
		}
		return m.deletePaths(ctx, []string{prefix})
	}
	if m.taskQueue == nil {
		return reset()
	}
	return m.taskQueue.drain(ctx, prefix, reset)
}

func (m *Meilisearch) Release(ctx context.Context) error {
	if m.taskQueue != nil {
		m.taskQueue.Stop()
	}
	return nil
}

func (m *Meilisearch) Clear(ctx context.Context) error {
	return m.Del(ctx, "/")
}

// EnqueueUpdate enqueues an update task to the task queue
func (m *Meilisearch) EnqueueUpdate(parent string, objs []model.Obj) {
	if m.taskQueue == nil {
		return
	}

	m.taskQueue.Enqueue(parent, objs)
}

// deletePaths removes each exact document and its descendants. Hashes keep
// equally named and case-sensitive sibling paths independent.
func (m *Meilisearch) deletePaths(ctx context.Context, paths []string) error {
	index := m.Client.Index(m.IndexUid)
	for chunk := range slices.Chunk(paths, 100) {
		ids := make([]string, 0, len(chunk))
		filters := make([]string, 0, len(chunk))
		for _, p := range chunk {
			id := hashPath(utils.FixAndCleanPath(p))
			ids = append(ids, id)
			filters = append(filters, fmt.Sprintf("parent_path_hashes = '%s'", id))
		}
		task, err := index.DeleteDocumentsByFilterWithContext(ctx, strings.Join(filters, " OR "))
		if err != nil {
			return err
		}
		if err := m.waitForTask(ctx, task); err != nil {
			return err
		}
		task, err = index.DeleteDocumentsWithContext(ctx, ids)
		if err != nil {
			return err
		}
		if err := m.waitForTask(ctx, task); err != nil {
			return err
		}
	}
	return nil
}
