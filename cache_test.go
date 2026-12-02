package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func fakeFetch(counter *int64, payload []byte) FetchFunc {
	return func(ctx context.Context, w io.Writer) (int64, string, error) {
		atomic.AddInt64(counter, 1)
		n, err := w.Write(payload)
		return int64(n), "video/mp4", err
	}
}

func newTestCache(t *testing.T) *DiskCache {
	t.Helper()
	c, err := NewDiskCache(t.TempDir(), 1<<30, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Second request for the same key must be a cache hit with no second download.
func TestCacheHitNoSecondDownload(t *testing.T) {
	c := newTestCache(t)
	var calls int64
	fetch := fakeFetch(&calls, []byte("hello-video-bytes"))
	key := cacheKey("dQw4w9WgXcQ", 18)
	ctx := context.Background()
	if _, hit, err := c.Ensure(ctx, key, "dQw4w9WgXcQ", 18, "sess1", fetch); err != nil || hit {
		t.Fatalf("first ensure hit=%v err=%v", hit, err)
	}
	if err := c.WaitFor(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := c.Ensure(ctx, key, "dQw4w9WgXcQ", 18, "sess2", fetch); err != nil || !hit {
		t.Fatalf("second ensure should be HIT hit=%v err=%v", hit, err)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("fetch called %d times, want 1", calls)
	}
	if c.Stats().Hits < 1 || c.Stats().Misses != 1 {
		t.Fatalf("stats %+v", c.Stats())
	}
	// File left by a previous run: fresh DiskCache over same dir must reuse it.
	c2, err := NewDiskCache(c.dir, 1<<30, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, hit, err := c2.Ensure(ctx, key, "dQw4w9WgXcQ", 18, "sess3", fetch); err != nil || !hit {
		t.Fatalf("cross-run ensure should be HIT hit=%v err=%v", hit, err)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("cross-run fetch called, total %d", calls)
	}
}

// Corrupt / size-mismatched file must be evicted and re-downloaded, never served.
func TestCacheCorruptEvictedAndRedownloaded(t *testing.T) {
	c := newTestCache(t)
	var calls int64
	fetch := fakeFetch(&calls, []byte("good-bytes-here"))
	key := cacheKey("vid12345678", 18)
	ctx := context.Background()
	_, _, _ = c.Ensure(ctx, key, "vid12345678", 18, "s1", fetch)
	_ = c.WaitFor(ctx, key)
	// Corrupt: truncate the file so it mismatches the sidecar size.
	if err := os.Truncate(filepath.Join(c.dir, key+".mp4"), 3); err != nil {
		t.Fatal(err)
	}
	// Drop the session so eviction is allowed.
	c.Dispose(key, "other") // no-op session; refcount for s1 remains -- release it:
	c.Release(key, "s1")
	// Dispose with s1 already released: force refcount check path by disposing s1 via a fresh acquire-free call
	// (Release above removed s1, so sanity expiry/refcount is 0.)
	if _, hit, err := c.Ensure(ctx, key, "vid12345678", 18, "s2", fetch); err != nil {
		t.Fatal(err)
	} else if hit {
		t.Fatal("corrupt file must not be a hit")
	}
	_ = c.WaitFor(ctx, key)
	if atomic.LoadInt64(&calls) != 2 {
		t.Fatalf("want re-download (2 fetches), got %d", calls)
	}
	b, err := os.ReadFile(filepath.Join(c.dir, key+".mp4"))
	if err != nil || !bytes.Equal(b, []byte("good-bytes-here")) {
		t.Fatalf("file after re-download: %q err=%v", b, err)
	}
}

// Refcounted disposal: file survives while another session uses it,
// is deleted when the last session disposes.
func TestCacheDisposeRefcount(t *testing.T) {
	c := newTestCache(t)
	var calls int64
	fetch := fakeFetch(&calls, []byte("data"))
	key := cacheKey("vid12345678", 22)
	ctx := context.Background()
	_, _, _ = c.Ensure(ctx, key, "vid12345678", 22, "alice", fetch)
	_ = c.WaitFor(ctx, key)
	_, _, _ = c.Ensure(ctx, key, "vid12345678", 22, "bob", fetch)
	if c.Dispose(key, "alice") {
		t.Fatal("file deleted while bob still holds it")
	}
	if _, err := os.Stat(filepath.Join(c.dir, key+".mp4")); err != nil {
		t.Fatal("file missing while bob holds it")
	}
	if !c.Dispose(key, "bob") {
		t.Fatal("last dispose should delete")
	}
	if _, err := os.Stat(filepath.Join(c.dir, key+".mp4")); !os.IsNotExist(err) {
		t.Fatal("file should be gone after last dispose")
	}
}

// TTL sweeper removes expired, unreferenced files; keeps referenced ones.
func TestCacheSweepTTL(t *testing.T) {
	c := newTestCache(t)
	c.ttl = time.Minute
	var calls int64
	fetch := fakeFetch(&calls, []byte("data"))
	key := cacheKey("vid12345678", 18)
	ctx := context.Background()
	_, _, _ = c.Ensure(ctx, key, "vid12345678", 18, "s1", fetch)
	_ = c.WaitFor(ctx, key)
	c.Release(key, "s1")
	// Backdate last access beyond TTL.
	c.mu.Lock()
	c.lastAcc[key] = c.now().Add(-2 * time.Minute)
	c.mu.Unlock()
	if n := c.Sweep(); n != 1 {
		t.Fatalf("sweep removed %d, want 1", n)
	}
}

// In-progress dedup: a second Ensure while downloading joins, one fetch total.
func TestCacheInflightDedup(t *testing.T) {
	c := newTestCache(t)
	var calls int64
	slow := func(ctx context.Context, w io.Writer) (int64, string, error) {
		atomic.AddInt64(&calls, 1)
		time.Sleep(100 * time.Millisecond)
		n, err := w.Write([]byte("slow-data"))
		return int64(n), "video/mp4", err
	}
	key := cacheKey("vid12345678", 18)
	ctx := context.Background()
	_, _, _ = c.Ensure(ctx, key, "vid12345678", 18, "s1", slow)
	_, hit, _ := c.Ensure(ctx, key, "vid12345678", 18, "s2", slow)
	_ = c.WaitFor(ctx, key)
	// s2 either joined in-flight (hit) or hit the completed file; either way 1 fetch.
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("dedup failed: %d fetches (second hit=%v)", calls, hit)
	}
	_ = hit
}
