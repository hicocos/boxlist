package s3

import (
	"context"
	"encoding/xml"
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

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func testDeleteStore(t *testing.T, handler http.HandlerFunc) *S3 {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	d := &S3{config: driver.Config{Name: "S3"}}
	d.additionWithFolderSizes.Addition = Addition{
		RootPath: driver.RootPath{RootFolderPath: "/vault"},
		Endpoint: srv.URL, Region: "test", Bucket: "test-bucket",
		AccessKeyID: "test", SecretAccessKey: "test", ForcePathStyle: true, ListObjectVersion: "v2",
	}
	if err := d.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d
}

func decodeDeletes(t *testing.T, r *http.Request) []string {
	t.Helper()
	var body struct {
		Objects []struct {
			Key     string
			Version string `xml:"VersionId"`
		} `xml:"Object"`
	}
	if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
	}
	var keys []string
	for _, obj := range body.Objects {
		if obj.Version != "" {
			t.Error("ordinary deletion must preserve version policy")
		}
		keys = append(keys, obj.Key)
	}
	if r.Method != "POST" || !r.URL.Query().Has("delete") || len(keys) == 0 || len(keys) > deleteBatchSize {
		t.Errorf("unexpected delete request %s %s count=%d", r.Method, r.URL, len(keys))
	}
	return keys
}

func TestRemoveBatchPaged(t *testing.T) {
	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			var mu sync.Mutex
			var deleted []string
			var pages, batches int
			d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				q := r.URL.Query()
				if r.Method == "GET" {
					pages++
					if q.Get("prefix") != "vault/dir/" || q.Has("delimiter") || pages > 2 {
						t.Errorf("wrong listing scope: %s", r.URL)
					}
					if pages == 1 {
						fmt.Fprint(w, "<ListBucketResult><IsTruncated>true</IsTruncated>")
						if version == "v2" {
							fmt.Fprint(w, "<NextContinuationToken>next</NextContinuationToken>")
						}
						for i := range 1000 {
							fmt.Fprintf(w, "<Contents><Key>vault/dir/nested/%04d</Key></Contents>", i)
						}
						fmt.Fprint(w, "</ListBucketResult>")
					} else {
						if version == "v2" && q.Get("continuation-token") != "next" || version == "v1" && q.Get("marker") != "vault/dir/nested/0999" {
							t.Errorf("missing cursor: %s", r.URL)
						}
						fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>vault/dir/子目录/.openlist</Key></Contents><Contents><Key>vault/dir/空/</Key></Contents></ListBucketResult>")
					}
					return
				}
				if pages != 2 {
					t.Error("started deleting before listing finished")
				}
				batches++
				fmt.Fprint(w, "<DeleteResult>")
				for _, key := range decodeDeletes(t, r) {
					deleted = append(deleted, key)
					fmt.Fprint(w, "<Deleted><Key>")
					xml.EscapeText(w, []byte(key))
					fmt.Fprint(w, "</Key></Deleted>")
				}
				fmt.Fprint(w, "</DeleteResult>")
			})
			d.ListObjectVersion = version
			objects := []model.Obj{
				&model.Object{Path: "/vault/dir", Name: "dir", IsFolder: true},
				&model.Object{Path: "/vault/图 & +", Name: "图 & +"},
			}
			var last driver.RemoveProgress
			err := d.RemoveBatch(t.Context(), "/", objects, func(p driver.RemoveProgress) {
				if p.Deleted < last.Deleted || p.Total < last.Total || p.Scanning && p.Deleted > 0 {
					t.Errorf("invalid progress %+v -> %+v", last, p)
				}
				last = p
			})
			if err != nil || !last.Objects || last.Scanning || last.Total != 1003 || last.Deleted != 1003 || last.Failed != 0 {
				t.Fatalf("progress %+v, error %v", last, err)
			}
			mu.Lock()
			defer mu.Unlock()
			slices.Sort(deleted)
			if batches != (1003+deleteBatchSize-1)/deleteBatchSize || len(slices.Compact(deleted)) != 1003 || !slices.Contains(deleted, "vault/图 & +") || !slices.Contains(deleted, "vault/dir/空/") || !slices.Contains(deleted, "vault/dir/子目录/.openlist") {
				t.Fatalf("incorrect scope or batches (%d/%d)", batches, len(deleted))
			}
		})
	}
}

func TestRemoveBatchRejectsInvalidListing(t *testing.T) {
	for _, body := range []string{
		"<Contents><Key>vault/dir-other/1</Key></Contents><IsTruncated>false</IsTruncated>",
		"<Contents><Key>vault/dir/1</Key></Contents><IsTruncated>true</IsTruncated>",
		"<Contents><Key>vault/dir/1</Key></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>same</NextContinuationToken>",
	} {
		d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("unsafe deletion")
			}
			fmt.Fprint(w, "<ListBucketResult>"+body+"</ListBucketResult>")
		})
		for _, p := range []string{"/vault/dir", "/", "/vault", "/other", "/vault/wrong/dir"} {
			err := d.RemoveBatch(t.Context(), "/", []model.Obj{&model.Object{Path: p, Name: "dir", IsFolder: true}}, func(driver.RemoveProgress) {})
			if err == nil {
				t.Fatalf("accepted unsafe listing/target %s", p)
			}
		}
	}
}

func TestRemoveBatchPartialError(t *testing.T) {
	var requests atomic.Int32
	d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
		keys := decodeDeletes(t, r)
		switch requests.Add(1) {
		case 1:
			if len(keys) != 3 {
				t.Errorf("wrong batch %v", keys)
			}
			fmt.Fprint(w, `<DeleteResult><Deleted><Key>vault/a</Key></Deleted><Error><Key>vault/b</Key><Code>SlowDown</Code></Error><Error><Key>vault/c</Key><Code>AccessDenied</Code></Error></DeleteResult>`)
		case 2:
			if !slices.Equal(keys, []string{"vault/b"}) {
				t.Errorf("retried %v", keys)
			}
			fmt.Fprint(w, "<DeleteResult><Deleted><Key>vault/b</Key></Deleted></DeleteResult>")
		default:
			t.Error("unexpected retry")
		}
	})
	var files []model.Obj
	for _, name := range []string{"a", "b", "c"} {
		files = append(files, &model.Object{Path: "/vault/" + name, Name: name})
	}
	var p driver.RemoveProgress
	err := d.RemoveBatch(t.Context(), "/", files, func(s driver.RemoveProgress) { p = s })
	if err == nil || !strings.Contains(err.Error(), "AccessDenied") || requests.Load() != 2 || p.Failed != 1 || p.Deleted != 2 || p.Retries != 1 || !p.Throttled {
		t.Fatalf("wrong result %+v, %v", p, err)
	}
}

func TestRemoveBatchThrottled(t *testing.T) {
	var requests atomic.Int32
	d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
		if keys := decodeDeletes(t, r); !slices.Equal(keys, []string{"vault/x"}) {
			t.Errorf("unexpected targets: %v", keys)
		}
		if requests.Add(1) <= 2 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
			fmt.Fprint(w, "<Error><Code>SlowDown</Code></Error>")
			return
		}
		fmt.Fprint(w, "<DeleteResult><Deleted><Key>vault/x</Key></Deleted></DeleteResult>")
	})
	var last driver.RemoveProgress
	start := time.Now()
	err := d.RemoveBatch(t.Context(), "/", []model.Obj{&model.Object{Path: "/vault/x", Name: "x"}}, func(p driver.RemoveProgress) {
		last = p
		if p.Failed != 0 {
			t.Errorf("reported a retry as a failure: %+v", p)
		}
	})
	if err != nil || last.Deleted != 1 || last.Retries != 2 || !last.Throttled || requests.Load() != 3 || time.Since(start) < 8*time.Second {
		t.Fatalf("throttle handling: %+v, %v", last, err)
	}
}

func TestRemoveBatchCancelThrottle(t *testing.T) {
	var requests atomic.Int32
	d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(429)
		fmt.Fprint(w, "<Error><Code>TooManyRequests</Code></Error>")
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	objects := []model.Obj{&model.Object{Path: "/vault/x", Name: "x"}}
	err := d.RemoveBatch(ctx, "/", objects, func(p driver.RemoveProgress) {
		if p.Throttled {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation during backoff: %v", err)
	}
	// A second job on this mount must observe the same Retry-After window.
	other, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	err = d.RemoveBatch(other, "/", objects, func(driver.RemoveProgress) {})
	if !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 1 {
		t.Fatalf("another job bypassed the limit: %d calls, %v", requests.Load(), err)
	}
}

func TestRemoveBatchCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("deleted after cancellation")
		}
		fmt.Fprint(w, "<ListBucketResult><Contents><Key>vault/dir/1</Key></Contents><IsTruncated>false</IsTruncated></ListBucketResult>")
	})
	err := d.RemoveBatch(ctx, "/", []model.Obj{&model.Object{Path: "/vault/dir", Name: "dir", IsFolder: true}}, func(s driver.RemoveProgress) {
		if s.Total > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestRemoveBatchUnsupportedAndIncomplete(t *testing.T) {
	for _, test := range []struct {
		name     string
		code     int
		body     string
		fallback bool
	}{
		{"single-object store", 405, "<Error><Code>MethodNotAllowed</Code></Error>", true},
		{"incomplete", 200, "<DeleteResult/>", false},
		{"unexpected retry", 200, "<DeleteResult><Error><Key>vault/other</Key><Code>SlowDown</Code></Error></DeleteResult>", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				if n == 1 {
					decodeDeletes(t, r)
					w.WriteHeader(test.code)
					fmt.Fprint(w, test.body)
					return
				}
				if !test.fallback || r.Method != "DELETE" || r.URL.Path != "/test-bucket/vault/nested/file" {
					t.Errorf("unexpected fallback %s %s", r.Method, r.URL)
				}
				w.WriteHeader(204)
			})
			var progress driver.RemoveProgress
			err := d.RemoveBatch(t.Context(), "/nested", []model.Obj{&model.Object{Path: "/vault/nested/file", Name: "file"}}, func(p driver.RemoveProgress) { progress = p })
			if test.fallback {
				if err != nil || requests.Load() != 2 || progress.Deleted != 1 {
					t.Fatalf("single delete: %+v %v", progress, err)
				}
			} else if err == nil || requests.Load() != 1 || progress.Failed != 1 || progress.Deleted != 0 {
				t.Fatalf("unexpected result %+v %v", progress, err)
			}
		})
	}
}

func TestDeletePaceSharedBeforeThrottle(t *testing.T) {
	var calls atomic.Int32
	d := testDeleteStore(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, "<DeleteResult>")
		for _, key := range decodeDeletes(t, r) {
			fmt.Fprintf(w, "<Deleted><Key>%s</Key></Deleted>", key)
		}
		fmt.Fprint(w, "</DeleteResult>")
	})
	objects := make([]model.Obj, deleteBatchSize+1)
	for i := range objects {
		name := fmt.Sprintf("key%d", i)
		objects[i] = &model.Object{Path: "/vault/" + name, Name: name}
	}
	start := time.Now()
	// Separate jobs must share the limit even before the first 429/503.
	for _, group := range [][]model.Obj{objects[:deleteBatchSize], objects[deleteBatchSize:]} {
		if err := d.RemoveBatch(t.Context(), "/", group, func(driver.RemoveProgress) {}); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); calls.Load() != 2 || elapsed < 500*time.Millisecond {
		t.Fatalf("sent %d requests in %s", calls.Load(), elapsed)
	}
}

func TestDeletePaceRecoveryAndCancellation(t *testing.T) {
	var p deletePacer
	p.slowDown(time.Second)
	p.slowDown(time.Second)
	if p.spacing != 2*time.Second {
		t.Fatalf("repeated throttle spacing = %s", p.spacing)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := p.next
	if err := p.wait(ctx, 1); !errors.Is(err, context.Canceled) || !before.Equal(p.next) {
		t.Fatal("canceled request reserved a slot")
	}
	p.next = time.Now()
	p.recoverAt = time.Now().Add(-time.Second)
	if err := p.wait(t.Context(), 1); err != nil || p.spacing != time.Second {
		t.Fatalf("did not gradually recover: %s, %v", p.spacing, err)
	}
}
