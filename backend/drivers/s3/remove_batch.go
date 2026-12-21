package s3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	awsclient "github.com/aws/aws-sdk-go/aws/client"
	"github.com/aws/aws-sdk-go/service/s3"
	"golang.org/x/sync/errgroup"
)

const deleteBatchSize = 1000

// Finish pagination before mutating any prefix. Spool only keys, so a large
// folder needs a bounded number of pages in memory and has an exact total.
func (d *S3) RemoveBatch(ctx context.Context, dir string, objects []model.Obj, report func(driver.RemoveProgress)) error {
	plan, err := os.CreateTemp("", "boxlist-remove-*")
	if err != nil {
		return err
	}
	defer os.Remove(plan.Name())
	defer plan.Close()
	enc := json.NewEncoder(plan)
	var mu sync.Mutex
	progress := driver.RemoveProgress{Objects: true, Scanning: true}
	report(progress)
	buffer := make([]string, 0, deleteBatchSize)
	appendKeys := func(name string, keys []string) error {
		mu.Lock()
		defer mu.Unlock()
		for _, k := range keys {
			buffer = append(buffer, k)
			if len(buffer) == deleteBatchSize {
				if err := enc.Encode(buffer); err != nil {
					return err
				}
				buffer = buffer[:0]
			}
		}
		progress.Total += int64(len(keys))
		progress.Current = name
		report(progress)
		return nil
	}

	root := getKey(utils.FixAndCleanPath(d.GetRootPath()), true)
	client, bucket, v2 := d.client, d.Bucket, d.ListObjectVersion == "v2"
	scans, scanCtx := errgroup.WithContext(ctx)
	scans.SetLimit(4)
	for _, obj := range objects {
		if scanCtx.Err() != nil {
			break
		}
		key := getKey(obj.GetPath(), obj.IsDir())
		expected := getKey(path.Join("/", root, dir, obj.GetName()), obj.IsDir())
		if key != expected || key == root || !strings.HasPrefix(key, root) {
			err = errors.New("invalid S3 deletion target")
			break
		}
		if !obj.IsDir() {
			if err = appendKeys(obj.GetName(), []string{key}); err != nil {
				break
			}
			continue
		}
		scans.Go(func() error {
			scanner := objectScanner{client: client, bucket: bucket, prefix: key, v2: v2}
			return scanner.walk(scanCtx, func(page []*s3.Object) error {
				keys := make([]string, 0, len(page))
				for _, item := range page {
					k := aws.StringValue(item.Key)
					if !strings.HasPrefix(k, key) {
						return errors.New("S3 returned an object outside the selected folder")
					}
					keys = append(keys, k)
				}
				return appendKeys(obj.GetName(), keys)
			})
		})
	}
	if err := errors.Join(err, scans.Wait(), ctx.Err()); err != nil {
		return err
	}
	if len(buffer) > 0 {
		if err := enc.Encode(buffer); err != nil {
			return err
		}
	}
	if _, err := plan.Seek(0, io.SeekStart); err != nil {
		return err
	}
	progress.Scanning, progress.Current = false, ""
	report(progress)
	var firstErr error
	record := func(deleted, failed int, err error) {
		mu.Lock()
		defer mu.Unlock()
		progress.Deleted += int64(deleted)
		progress.Failed += int64(failed)
		if firstErr == nil {
			firstErr = err
		}
		report(progress)
	}
	dec := json.NewDecoder(plan)
	retryer := deleteRetryer{
		DefaultRetryer: awsclient.DefaultRetryer{
			NumMaxRetries: 6, MinThrottleDelay: 2 * time.Second, MaxThrottleDelay: 20 * time.Second,
		},
		pace: &d.deletePace,
		notify: func(throttled bool) {
			mu.Lock()
			defer mu.Unlock()
			progress.Retries++
			progress.Throttled = progress.Throttled || throttled
			report(progress)
		},
	}
	var deletes errgroup.Group
	deletes.SetLimit(3)
	var readErr error
	for ctx.Err() == nil {
		var keys []string
		if err := dec.Decode(&keys); err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
		deletes.Go(func() error {
			deleteKeys(ctx, client, bucket, keys, record, retryer)
			return nil
		})
	}
	deletes.Wait()
	return errors.Join(ctx.Err(), readErr, firstErr)
}

type recordDelete func(deleted, failed int, err error)

// The SDK retries transient HTTP errors. HTTP 200 can still contain individual
// errors, so retry only those keys, never the successful part of a batch.
func deleteKeys(ctx context.Context, client *s3.S3, bucket string, keys []string, record recordDelete, retryer deleteRetryer) {
	for attempt := 0; len(keys) != 0 && ctx.Err() == nil; attempt++ {
		ids := make([]*s3.ObjectIdentifier, len(keys))
		for i := range keys {
			ids[i] = &s3.ObjectIdentifier{Key: &keys[i]}
		}
		requestCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		result, err := client.DeleteObjectsWithContext(requestCtx, &s3.DeleteObjectsInput{
			Bucket: &bucket, Delete: &s3.Delete{Objects: ids},
		}, retryer.configure)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var apiErr awserr.Error
			if errors.As(err, &apiErr) && (apiErr.Code() == "NotImplemented" || apiErr.Code() == "MethodNotAllowed") {
				// Some S3-compatible stores only implement single-object DELETE.
				for _, id := range ids {
					if ctx.Err() != nil {
						return
					}
					oneCtx, stop := context.WithTimeout(ctx, 3*time.Minute)
					_, err := client.DeleteObjectWithContext(oneCtx, &s3.DeleteObjectInput{Bucket: &bucket, Key: id.Key}, retryer.configure)
					stop()
					if err != nil {
						record(0, 1, err)
					} else {
						record(1, 0, nil)
					}
				}
				return
			}
			record(0, len(keys), err)
			return
		}
		if !validDeleteResponse(keys, result) {
			record(0, len(keys), errors.New("incomplete or unexpected S3 DeleteObjects response"))
			return
		}
		record(len(result.Deleted), 0, nil)
		retry := make([]string, 0, len(result.Errors))
		throttled := false
		for _, item := range result.Errors {
			key, code := *item.Key, aws.StringValue(item.Code)
			switch code {
			case "InternalError", "ServiceUnavailable", "SlowDown", "RequestTimeout", "Throttling":
				if attempt < retryer.MaxRetries() {
					retry = append(retry, key)
					throttled = throttled || code == "SlowDown" || code == "Throttling"
					continue
				}
			}
			record(0, 1, fmt.Errorf("%s: %s", path.Base(key), code))
		}
		keys = retry
		if len(keys) > 0 {
			delay := min(time.Second<<attempt, 20*time.Second)
			retryer.notify(throttled)
			if throttled {
				retryer.pace.slowDown(delay)
			} else if aws.SleepWithContext(ctx, delay) != nil {
				return
			}
		}
	}
}

// A response must account for each requested key exactly once. In particular,
// a key from an unexpected error entry must never become a retry target.
func validDeleteResponse(keys []string, result *s3.DeleteObjectsOutput) bool {
	if len(result.Deleted)+len(result.Errors) != len(keys) {
		return false
	}
	pending := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		pending[k] = struct{}{}
	}
	if len(pending) != len(keys) {
		return false
	}
	for _, item := range result.Deleted {
		delete(pending, aws.StringValue(item.Key))
	}
	for _, item := range result.Errors {
		delete(pending, aws.StringValue(item.Key))
	}
	return len(pending) == 0
}
