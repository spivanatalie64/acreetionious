package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// On-disk video cache for the /watch playback flow.
//
// Flow: Ensure() is called when a watch page opens.
//  1. REUSE CHECK FIRST (disk is truth): if a complete file for the key
//     already exists and passes sanity (non-zero, not .part, sidecar
//     expected size matches actual size when recorded, not TTL-expired),
//     it is reused -- no download. Hits counter++.
//  2. If a .part download for the key is already in progress, the caller
//     joins/waits on that same download (dedup).
//  3. If an existing file is stale/truncated/size-mismatched, it is
//     disposed of first, then a fresh download starts. Misses counter++.
// Downloads write to <key>.part and are atomically renamed on completion,
// with a <key>.json sidecar recording expected size / content type.
// Sessions refcount each key: Dispose(session) deletes the file only when
// the last session leaves; a TTL sweeper (CacheTTL after last access)
// removes anything whose dispose beacon was lost. Files are never deleted
// while a session still holds them.

const (
	DefaultCacheMaxBytes = 2 << 30 // 2 GiB
	DefaultCacheTTL      = 10 * time.Minute
	MaxConcurrentDL      = 3
)

type cacheMeta struct {
	Key         string    `json:"key"`
	VideoID     string    `json:"videoId"`
	Itag        int       `json:"itag"`
	Size        int64     `json:"size"`
	ContentType string    `json:"contentType"`
	Created     time.Time `json:"created"`
}

type download struct {
	done chan struct{}
	err  error
}

type DiskCache struct {
	dir      string
	maxBytes int64
	ttl      time.Duration
	now      func() time.Time // injectable for tests

	mu        sync.Mutex
	sessions  map[string]map[string]bool // key -> session ids
	lastAcc   map[string]time.Time
	inflight  map[string]*download
	hits      int64
	misses    int64
	evictions int64
	sem       chan struct{}
}

func cacheKey(videoID string, itag int) string {
	// video IDs are [A-Za-z0-9_-]{11}; sanitize defensively anyway.
	var b strings.Builder
	for _, r := range videoID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return fmt.Sprintf("%s_%d", b.String(), itag)
}

func NewDiskCache(dir string, maxBytes int64, ttl time.Duration) (*DiskCache, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	c := &DiskCache{dir: dir, maxBytes: maxBytes, ttl: ttl, now: time.Now,
		sessions: map[string]map[string]bool{}, lastAcc: map[string]time.Time{},
		inflight: map[string]*download{}, sem: make(chan struct{}, MaxConcurrentDL)}
	c.CleanStaleParts()
	c.Reconcile()
	return c, nil
}

func (c *DiskCache) filePath(key string) string { return filepath.Join(c.dir, key+".mp4") }
func (c *DiskCache) partPath(key string) string { return filepath.Join(c.dir, key+".part") }
func (c *DiskCache) metaPath(key string) string { return filepath.Join(c.dir, key+".json") }

// CleanStaleParts removes leftover .part files (called on service start).
func (c *DiskCache) CleanStaleParts() {
	entries, _ := os.ReadDir(c.dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
}

// Reconcile rebuilds last-access bookkeeping from what is actually on disk.
func (c *DiskCache) Reconcile() {
	entries, _ := os.ReadDir(c.dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mp4") {
			key := strings.TrimSuffix(e.Name(), ".mp4")
			if info, err := e.Info(); err == nil {
				c.lastAcc[key] = info.ModTime()
			}
		}
	}
}

// sanityCheck reports whether the complete file for key is servable.
// Returns (ok, reason). Caller must hold no lock (does its own stat).
func (c *DiskCache) sanityCheck(key string) (bool, string) {
	fi, err := os.Stat(c.filePath(key))
	if err != nil {
		return false, "missing"
	}
	if fi.Size() == 0 {
		return false, "zero-size"
	}
	// Expected size from sidecar, if recorded, must match exactly.
	if mb, err := os.ReadFile(c.metaPath(key)); err == nil {
		var m cacheMeta
		if err := json.Unmarshal(mb, &m); err == nil && m.Size > 0 && m.Size != fi.Size() {
			return false, fmt.Sprintf("size-mismatch sidecar=%d actual=%d", m.Size, fi.Size())
		}
	}
	c.mu.Lock()
	la, known := c.lastAcc[key]
	c.mu.Unlock()
	if known && c.now().Sub(la) > c.ttl && c.refCount(key) == 0 {
		return false, "expired"
	}
	return true, ""
}

func (c *DiskCache) refCount(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sessions[key])
}

func (c *DiskCache) acquire(key, session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[key] == nil {
		c.sessions[key] = map[string]bool{}
	}
	c.sessions[key][session] = true
	c.lastAcc[key] = c.now()
}

// Release drops a session without deleting (TTL sweeper will clean up).
func (c *DiskCache) Release(key, session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sessions[key], session)
	c.lastAcc[key] = c.now()
}

// Dispose is the dispose-on-leave path: drop the session, and delete the
// file only when no session still uses it. Returns true if file deleted.
func (c *DiskCache) Dispose(key, session string) bool {
	c.mu.Lock()
	delete(c.sessions[key], session)
	remaining := len(c.sessions[key])
	c.mu.Unlock()
	if remaining > 0 {
		return false
	}
	c.deleteFile(key)
	return true
}

func (c *DiskCache) deleteFile(key string) {
	_ = os.Remove(c.filePath(key))
	_ = os.Remove(c.metaPath(key))
	_ = os.Remove(c.partPath(key))
	c.mu.Lock()
	delete(c.lastAcc, key)
	c.mu.Unlock()
}

// FetchFunc writes the full content to w and returns bytes written and
// the content type. It abstracts the network so tests can count calls.
type FetchFunc func(ctx context.Context, w io.Writer) (int64, string, error)

// Ensure returns the path of a complete (or in-progress) cache file for
// key, reusing an existing valid file or joining an in-flight download
// before ever starting a new one. session is refcounted either way.
func (c *DiskCache) Ensure(ctx context.Context, key, videoID string, itag int, session string, fetch FetchFunc) (string, bool, error) {
	// 1. Reuse check against disk (disk is truth, reconciled each call).
	if ok, _ := c.sanityCheck(key); ok {
		c.acquire(key, session)
		c.mu.Lock()
		c.hits++
		c.mu.Unlock()
		log.Printf("cache HIT %s", key)
		return c.filePath(key), true, nil
	}
	// Existing file present but failed sanity -> dispose, then fresh download.
	if _, err := os.Stat(c.filePath(key)); err == nil {
		if c.refCount(key) == 0 {
			log.Printf("cache EVICT corrupt/stale %s", key)
			c.deleteFile(key)
			c.mu.Lock()
			c.evictions++
			c.mu.Unlock()
		}
	}
	c.acquire(key, session)

	// 2. Join an in-flight download if one exists.
	c.mu.Lock()
	if dl, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-dl.done:
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
		if dl.err != nil {
			return "", false, dl.err
		}
		c.mu.Lock()
		c.hits++ // joined download counts as a hit (no second download)
		c.mu.Unlock()
		return c.filePath(key), true, nil
	}
	dl := &download{done: make(chan struct{})}
	c.inflight[key] = dl
	c.misses++
	c.mu.Unlock()
	log.Printf("cache MISS %s -- downloading", key)

	// 3. Fresh download (semaphore-capped), .part -> atomic rename.
	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.inflight, key)
			c.mu.Unlock()
			close(dl.done)
		}()
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-ctx.Done():
			dl.err = ctx.Err()
			return
		}
		// Detached context: the download must outlive the HTTP request
		// that started it (the watch page returns immediately).
		dlCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		dl.err = c.download(dlCtx, key, videoID, itag, fetch)
		if dl.err != nil {
			log.Printf("cache download FAILED %s: %v", key, dl.err)
		} else {
			log.Printf("cache download COMPLETE %s", key)
		}
		if dl.err == nil {
			c.evictLRU()
		}
	}()
	// The watch page does not block on the download: it returns the key
	// immediately and the player polls /cache/<key>. Ensure's contract for
	// the HTTP layer is therefore: return at once once reuse/join/start is
	// decided. Callers that need completion (tests) use WaitFor.
	return c.filePath(key), false, nil
}

// WaitFor blocks until any in-flight download for key finishes.
func (c *DiskCache) WaitFor(ctx context.Context, key string) error {
	c.mu.Lock()
	dl, ok := c.inflight[key]
	c.mu.Unlock()
	if !ok {
		return nil
	}
	select {
	case <-dl.done:
		return dl.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *DiskCache) download(ctx context.Context, key, videoID string, itag int, fetch FetchFunc) error {
	tmp, err := os.Create(c.partPath(key))
	if err != nil {
		return err
	}
	n, ct, ferr := fetch(ctx, tmp)
	cerr := tmp.Close()
	if ferr != nil {
		_ = os.Remove(c.partPath(key))
		return ferr
	}
	if cerr != nil {
		_ = os.Remove(c.partPath(key))
		return cerr
	}
	if n == 0 {
		_ = os.Remove(c.partPath(key))
		return fmt.Errorf("download produced 0 bytes")
	}
	meta := cacheMeta{Key: key, VideoID: videoID, Itag: itag, Size: n, ContentType: ct, Created: c.now()}
	mb, _ := json.Marshal(meta)
	if err := os.WriteFile(c.metaPath(key), mb, 0o644); err != nil {
		return err
	}
	if err := os.Rename(c.partPath(key), c.filePath(key)); err != nil {
		return err
	}
	c.mu.Lock()
	c.lastAcc[key] = c.now()
	c.mu.Unlock()
	return nil
}

// Status describes a key for the /cache endpoint.
func (c *DiskCache) Status(key string) (complete bool, inProgress bool, size int64) {
	if fi, err := os.Stat(c.filePath(key)); err == nil {
		return true, false, fi.Size()
	}
	c.mu.Lock()
	_, flying := c.inflight[key]
	c.mu.Unlock()
	if fi, err := os.Stat(c.partPath(key)); err == nil {
		return false, flying, fi.Size()
	}
	return false, flying, 0
}

// Sweep deletes TTL-expired files with no active sessions. Returns count.
func (c *DiskCache) Sweep() int {
	entries, _ := os.ReadDir(c.dir)
	n := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".mp4") {
			continue
		}
		key := strings.TrimSuffix(e.Name(), ".mp4")
		c.mu.Lock()
		la := c.lastAcc[key]
		refs := len(c.sessions[key])
		c.mu.Unlock()
		if refs == 0 && c.now().Sub(la) > c.ttl {
			c.deleteFile(key)
			n++
		}
	}
	return n
}

func (c *DiskCache) totalBytes() int64 {
	entries, _ := os.ReadDir(c.dir)
	var total int64
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mp4") {
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
	}
	return total
}

func (c *DiskCache) evictLRU() {
	for c.totalBytes() > c.maxBytes {
		type cand struct {
			key string
			la  time.Time
		}
		var cands []cand
		c.mu.Lock()
		for k, la := range c.lastAcc {
			if len(c.sessions[k]) == 0 {
				if _, flying := c.inflight[k]; !flying {
					cands = append(cands, cand{k, la})
				}
			}
		}
		c.mu.Unlock()
		if len(cands) == 0 {
			return
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].la.Before(cands[j].la) })
		c.deleteFile(cands[0].key)
		c.mu.Lock()
		c.evictions++
		c.mu.Unlock()
	}
}

type CacheStats struct {
	Hits      int64  `json:"hits"`
	Misses    int64  `json:"misses"`
	Evictions int64  `json:"evictions"`
	Bytes     int64  `json:"bytes"`
	MaxBytes  int64  `json:"maxBytes"`
	Dir       string `json:"dir"`
}

func (c *DiskCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{Hits: c.hits, Misses: c.misses, Evictions: c.evictions, Bytes: c.totalBytes(), MaxBytes: c.maxBytes, Dir: c.dir}
}

// StartSweeper runs Sweep periodically until ctx is done.
func (c *DiskCache) StartSweeper(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n := c.Sweep(); n > 0 {
				log.Printf("cache sweep removed %d expired files", n)
			}
		}
	}
}

// fetchFromURL is the production FetchFunc: a RESUMABLE download of an
// upstream googlevideo URL. Streams through some proxies (and googlevideo
// itself) get cut mid-transfer; because googlevideo honours Range, the
// downloader keeps every byte already written and re-requests from the
// exact offset until the Content-Range total is reached. It falls back
// to a plain stream when the server answers 200 instead of 206.
func fetchFromURL(rawURL string) FetchFunc {
	return func(ctx context.Context, w io.Writer) (int64, string, error) {
		var written int64
		var total int64 = -1
		contentType := ""
		failures := 0
		for {
			if total >= 0 && written >= total {
				return written, contentType, nil
			}
			if failures > 60 {
				return written, contentType, fmt.Errorf("download stalled at %d/%d bytes", written, total)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
			if err != nil {
				return written, contentType, err
			}
			req.Header.Set("User-Agent", "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip")
			if written > 0 || total >= 0 {
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-", written))
			}
			resp, err := downloadHTTPClient.Do(req)
			if err != nil {
				failures++
				select {
				case <-ctx.Done():
					return written, contentType, ctx.Err()
				case <-time.After(300 * time.Millisecond):
				}
				continue
			}
			if resp.StatusCode == 416 && total >= 0 && written >= total {
				resp.Body.Close()
				return written, contentType, nil
			}
			if resp.StatusCode != 200 && resp.StatusCode != 206 {
				resp.Body.Close()
				return written, contentType, fmt.Errorf("upstream download: HTTP %d", resp.StatusCode)
			}
			if contentType == "" {
				contentType = resp.Header.Get("Content-Type")
			}
			if cr := resp.Header.Get("Content-Range"); cr != "" {
				// bytes start-end/total
				if i := strings.LastIndex(cr, "/"); i >= 0 {
					if tv, err := strconv.ParseInt(strings.TrimSpace(cr[i+1:]), 10, 64); err == nil {
						total = tv
					}
				}
			} else if resp.StatusCode == 200 && resp.ContentLength > 0 && total < 0 {
				total = resp.ContentLength
			}
			n, copyErr := io.Copy(w, resp.Body)
			resp.Body.Close()
			written += n
			if copyErr == nil && resp.StatusCode == 200 && total < 0 {
				// Plain complete stream with no length info.
				return written, contentType, nil
			}
			if n == 0 && copyErr != nil {
				failures++
				select {
				case <-ctx.Done():
					return written, contentType, ctx.Err()
				case <-time.After(300 * time.Millisecond):
				}
			}
			// Loop: either finished (checked at top) or resume from offset.
		}
	}
}
