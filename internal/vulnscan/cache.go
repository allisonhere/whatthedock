package vulnscan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Cache keeps reports by image ID. A report stays valid for the image it
// was made from (the image can't change under the same ID); it only goes
// stale when the vulnerability database moves on.
type Cache struct {
	// Dir holds one JSON file per image; empty keeps reports in memory only.
	Dir string

	mu     sync.Mutex
	memory map[string]Report
}

// DefaultCacheDir is the per-user cache directory for reports.
func DefaultCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "whatthedock", "vulnscan")
}

// NewCache makes a cache in dir ("" for memory only).
func NewCache(dir string) *Cache { return &Cache{Dir: dir, memory: map[string]Report{}} }

const cacheVersion = 1

type savedReport struct {
	Version int
	Report  Report
}

func cacheKey(imageID string) string {
	id := strings.TrimPrefix(strings.TrimSpace(imageID), "sha256:")
	if len(id) == 64 && isHex(id) {
		return id
	}
	sum := sha256.Sum256([]byte(imageID))
	return "ref-" + hex.EncodeToString(sum[:16])
}

func isHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// Get returns the cached report for an image.
func (c *Cache) Get(imageID string) (Report, bool) {
	if c == nil || imageID == "" {
		return Report{}, false
	}
	key := cacheKey(imageID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.memory == nil {
		c.memory = map[string]Report{}
	}
	if r, ok := c.memory[key]; ok {
		return r, true
	}
	if c.Dir == "" {
		return Report{}, false
	}
	data, err := os.ReadFile(filepath.Join(c.Dir, key+".json"))
	if err != nil {
		return Report{}, false
	}
	var saved savedReport
	if json.Unmarshal(data, &saved) != nil || saved.Version != cacheVersion {
		return Report{}, false
	}
	c.memory[key] = saved.Report
	return saved.Report, true
}

// Put stores a report under its ImageID.
func (c *Cache) Put(r Report) error {
	if c == nil {
		return nil
	}
	if r.ImageID == "" {
		return errors.New("report has no image ID")
	}
	key := cacheKey(r.ImageID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.memory == nil {
		c.memory = map[string]Report{}
	}
	c.memory[key] = r
	if c.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(c.Dir, ".report-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(savedReport{cacheVersion, r}); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(c.Dir, key+".json"))
}

// Prune removes saved reports older than maxAge, so images long since
// deleted don't pile up.
func (c *Cache) Prune(maxAge time.Duration) {
	if c == nil || c.Dir == "" {
		return
	}
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(c.Dir, e.Name()))
		}
	}
}

// Stale reports whether r was scanned with an older database than db.
func (r Report) Stale(db time.Time) bool {
	return !db.IsZero() && r.DBUpdated.Before(db.Add(-time.Minute))
}
