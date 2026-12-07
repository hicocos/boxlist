package s3

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenListTeam/OpenList/v4/cmd/flags"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/aws/aws-sdk-go/aws"
	log "github.com/sirupsen/logrus"
)

type folderSizeSnapshot struct {
	Source    string           `json:"source"`
	UpdatedAt time.Time        `json:"updated_at"`
	Sizes     map[string]int64 `json:"sizes"`
}

type folderSizeCache struct {
	file   string
	source string
	scan   func(context.Context) (map[string]int64, error)
	ctx    context.Context
	cancel context.CancelFunc
	view   atomic.Pointer[folderSizeSnapshot]

	mu      sync.Mutex
	running chan struct{}
}

func (d *S3) loadFolderSizeCache() *folderSizeCache {
	root := utils.FixAndCleanPath(d.GetRootPath())
	placeholder := getPlaceholderName(d.Placeholder)
	identity := fmt.Sprintf("%q/%q/%q/%q/%q/%q/%q", d.Endpoint, d.Region, d.Bucket, root, placeholder, d.AccessKeyID, d.ListObjectVersion)
	scanner := folderSizeScanner{
		client: d.getClient(ClientTypeNormal, aws.NewConfig().WithMaxRetries(0)),
		bucket: d.Bucket, prefix: getKey(root, true),
		placeholder: placeholder, v2: d.ListObjectVersion == "v2",
	}
	ctx, cancel := context.WithCancel(context.Background())
	cache := &folderSizeCache{
		file:   filepath.Join(flags.DataDir, "s3-folder-sizes", strconv.FormatUint(uint64(d.ID), 10)+".json"),
		source: fmt.Sprintf("%x", sha256.Sum256([]byte(identity))),
		scan:   scanner.scan,
		ctx:    ctx,
		cancel: cancel,
	}
	cache.load()
	return cache
}

func (d *S3) CachedFolderSizes() func(string) (int64, bool) {
	cache := d.folderSizes.Load()
	if cache == nil {
		return nil
	}
	snapshot := cache.view.Load()
	if snapshot == nil {
		return nil
	}
	return func(folder string) (int64, bool) {
		size, ok := snapshot.Sizes[getKey(utils.FixAndCleanPath(folder), true)]
		return size, ok
	}
}

func (d *S3) FolderSizesEnabled() bool {
	return d.folderSizes.Load() != nil
}

func (d *S3) StopFolderSizes() {
	if cache := d.folderSizes.Swap(nil); cache != nil {
		cache.mu.Lock()
		cache.cancel()
		running := cache.running
		cache.mu.Unlock()
		if running != nil {
			<-running
		}
	}
}

func (d *S3) RefreshFolderSizes() bool {
	cache := d.folderSizes.Load()
	if cache == nil {
		return false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.ctx.Err() != nil {
		return false
	}
	if cache.running == nil {
		cache.running = make(chan struct{})
		go cache.refresh()
	}
	return true
}

func (c *folderSizeCache) load() {
	f, err := os.Open(c.file)
	if err == nil {
		var snapshot folderSizeSnapshot
		err = json.NewDecoder(f).Decode(&snapshot)
		f.Close()
		if err == nil && snapshot.Source == c.source && snapshot.Sizes != nil {
			c.view.Store(&snapshot)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warnf("S3 folder sizes: load cache: %v", err)
	}
}

func (c *folderSizeCache) refresh() {
	defer func() {
		c.mu.Lock()
		close(c.running)
		c.running = nil
		c.mu.Unlock()
	}()

	sizes, err := c.scan(c.ctx)
	if c.ctx.Err() != nil {
		return
	}
	if err == nil {
		snapshot := &folderSizeSnapshot{Source: c.source, UpdatedAt: time.Now(), Sizes: sizes}
		if err = c.save(snapshot); err == nil {
			c.view.Store(snapshot)
		}
	}
	if err != nil {
		log.Warnf("S3 folder sizes: refresh cache %s: %v", filepath.Base(c.file), err)
	}
}

func (c *folderSizeCache) save(snapshot *folderSizeSnapshot) error {
	dir := filepath.Dir(c.file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(snapshot)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), c.file)
}

// Each key contributes to the sizes of its parent directories. Directory
// markers establish empty directories without adding their own bytes.
func addFolderSizes(sizes map[string]int64, root, key, placeholder string, size int64) {
	relative, ok := strings.CutPrefix(key, root)
	if !ok || relative == "" {
		return
	}
	name := strings.TrimSuffix(relative, "/")
	if name == "." || name == ".." || strings.HasPrefix(name, "../") || path.Clean(name) != name {
		return
	}
	if strings.HasSuffix(relative, "/") {
		relative = name
		size = 0
	} else {
		if path.Base(relative) == placeholder {
			size = 0
		}
		relative = path.Dir(relative)
	}
	for relative != "." && relative != "/" {
		sizes[root+relative+"/"] += size
		relative = path.Dir(relative)
	}
	sizes[root] += size
}
