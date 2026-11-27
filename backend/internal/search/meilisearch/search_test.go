package meilisearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/meilisearch/meilisearch-go"
)

func TestGetListsOnlyDirectChildrenAtRoot(t *testing.T) {
	rootFilter := fmt.Sprintf("parent_hash = '%s'", hashPath("/"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var query meilisearch.DocumentsQuery
		if r.Method != http.MethodPost || r.URL.Path != "/indexes/files/documents/fetch" {
			t.Errorf("unfiltered document request %s %s", r.Method, r.URL.Path)
		} else if err := json.NewDecoder(r.Body).Decode(&query); err != nil || query.Filter != rootFilter {
			t.Errorf("got filter %v, err %v; want %s", query.Filter, err, rootFilter)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[],"total":0}`)
	}))
	defer server.Close()
	m := &Meilisearch{Client: meilisearch.New(server.URL), IndexUid: "files"}
	for _, parent := range []string{"/", ""} {
		if _, err := m.Get(t.Context(), parent); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWritesWaitForTaskOutcome(t *testing.T) {
	for _, tc := range []struct {
		name       string
		run        func(context.Context, *Meilisearch) error
		writes     int32
		lastStatus string
	}{
		{"add", func(ctx context.Context, m *Meilisearch) error {
			return m.Index(ctx, model.SearchNode{Parent: "/", Name: "one"})
		}, 1, "succeeded"},
		{"delete", func(ctx context.Context, m *Meilisearch) error { return m.Del(ctx, "/folder") }, 2, "failed"},
		{"clear", func(ctx context.Context, m *Meilisearch) error { return m.Clear(ctx) }, 1, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes, polls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasPrefix(r.URL.Path, "/tasks/") {
					status := "succeeded"
					if writes.Load() == tc.writes {
						status = tc.lastStatus
					}
					if polls.Add(1) == 1 {
						status = "processing"
					}
					fmt.Fprintf(w, `{"status":%q,"error":{"message":"remote task detail"}}`, status)
					return
				}
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprintf(w, `{"taskUid":%d,"status":"enqueued"}`, writes.Add(1))
			}))
			defer server.Close()
			m := &Meilisearch{Client: meilisearch.New(server.URL), IndexUid: "files"}
			err := tc.run(t.Context(), m)
			if tc.lastStatus == "succeeded" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.lastStatus) || !strings.Contains(err.Error(), "remote task detail") {
				t.Fatalf("got %v, want terminal status %q and remote error", err, tc.lastStatus)
			}
			if writes.Load() != tc.writes || polls.Load() != tc.writes+1 {
				t.Fatalf("got %d writes and %d polls", writes.Load(), polls.Load())
			}
		})
	}
}

func TestClearWaitsForActiveQueueAndDiscardsPendingSnapshots(t *testing.T) {
	entered, ack := make(chan struct{}), make(chan struct{})
	var writes atomic.Int32
	var acknowledged atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/indexes/files/documents/fetch":
			fmt.Fprint(w, `{"results":[]}`)
		case r.URL.Path == "/tasks/1":
			close(entered)
			select {
			case <-ack:
			case <-r.Context().Done():
				return
			}
			acknowledged.Store(true)
			fmt.Fprint(w, `{"status":"succeeded"}`)
		case r.URL.Path == "/tasks/2":
			fmt.Fprint(w, `{"status":"succeeded"}`)
		default:
			if r.Method == http.MethodDelete && !acknowledged.Load() {
				t.Error("cleared before previous write completed")
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"taskUid":%d}`, writes.Add(1))
		}
	}))
	defer server.Close()
	m := &Meilisearch{Client: meilisearch.New(server.URL), IndexUid: "files"}
	q := NewTaskQueueManager(m)
	m.taskQueue = q
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q.Enqueue("/library", []model.Obj{&model.Object{Name: "old"}})
	done := make(chan error, 1)
	go func() { done <- q.drain(ctx, "", nil) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("update did not reach remote task")
	}
	q.Enqueue("/library", []model.Obj{&model.Object{Name: "stale"}})
	short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	if err := m.Clear(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("concurrent clear: %v", err)
	}
	stop()
	close(ack)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := m.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.drain(ctx, "", nil); err != nil {
		t.Fatal(err)
	}
	if writes.Load() != 2 {
		t.Fatalf("queued writes survived clear: got %d total operations, want 2", writes.Load())
	}
}

func TestPartialResetPreservesQueuedSiblings(t *testing.T) {
	var mu sync.Mutex
	var added, deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/indexes/files/documents/fetch":
			var query meilisearch.DocumentsQuery
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Error(err)
			}
			if query.Filter == fmt.Sprintf("parent_hash = '%s'", hashPath("/")) {
				fmt.Fprint(w, `{"results":[{"parent":"/","name":"tree","is_dir":true}]}`)
			} else {
				fmt.Fprint(w, `{"results":[]}`)
			}
			return
		case "/indexes/files/documents/delete-batch":
			var ids []string
			if err := json.NewDecoder(r.Body).Decode(&ids); err != nil {
				t.Error(err)
			}
			mu.Lock()
			deleted = append(deleted, ids...)
			mu.Unlock()
		case "/tasks/1":
			fmt.Fprint(w, `{"status":"succeeded"}`)
			return
		case "/indexes/files/documents":
			if r.Method == http.MethodGet {
				if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("fields") != "id" {
					t.Errorf("unexpected count parameters: %s", r.URL.RawQuery)
				}
				fmt.Fprint(w, `{"results":[{"id":"one"}],"total":17}`)
				return
			}
			var docs []searchDocument
			if err := json.NewDecoder(r.Body).Decode(&docs); err != nil {
				t.Error(err)
			}
			mu.Lock()
			for _, doc := range docs {
				added = append(added, doc.Name)
			}
			mu.Unlock()
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"taskUid":1}`)
	}))
	defer server.Close()
	m := &Meilisearch{Client: meilisearch.New(server.URL), IndexUid: "files"}
	m.taskQueue = NewTaskQueueManager(m)
	for path, name := range map[string]string{"/": "ancestor", "/tree/a": "stale", "/tree/a/inside": "stale child", "/tree/ab": "sibling"} {
		m.EnqueueUpdate(path, []model.Obj{&model.Object{Name: name}})
	}
	if err := m.Del(t.Context(), "/tree/a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Index(t.Context(), model.SearchNode{Parent: "/tree/a", Name: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := m.taskQueue.drain(t.Context(), "", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"ancestor", "new", "sibling"}; !slices.Equal(added, want) {
		t.Fatalf("indexed %v, want %v", added, want)
	}
	if !slices.Equal(deleted, []string{hashPath("/tree/a")}) {
		t.Fatalf("partial reset deleted other paths: %v", deleted)
	}
	if count, err := m.Count(t.Context()); err != nil || count != 17 {
		t.Fatalf("got count=%d, err=%v", count, err)
	}
}
