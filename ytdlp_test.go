package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// resetYtdlpTestState clears package-level caches and the semaphore
// between tests. No test in this package calls t.Parallel.
func resetYtdlpTestState(t *testing.T) {
	t.Helper()
	ytdlpCache.Lock()
	ytdlpCache.m = map[string]ytdlpCacheEntry{}
	ytdlpCache.Unlock()
	ytdlpFail.Lock()
	ytdlpFail.m = map[string]ytdlpFailEntry{}
	ytdlpFail.Unlock()
	ytdlpInflight.Lock()
	ytdlpInflight.m = map[string]*ytdlpCall{}
	ytdlpInflight.Unlock()
	ytdlpSem = make(chan struct{}, defaultYtdlpMaxConcurrent)
}

// writeFakeYtdlp writes a shell stand-in for the yt-dlp binary.
func writeFakeYtdlp(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeJSON prints a minimal valid yt-dlp -j document for the watch URL
// in the last argument.
const fakeJSON = `for a in "$@"; do last="$a"; done
id="${last##*v=}"
printf '{"id":"%s","title":"T","channel":"C","duration":1,"formats":[{"format_id":"18","url":"https://example.test/%s.mp4","ext":"mp4","vcodec":"avc1","acodec":"mp4a","height":360,"width":640,"tbr":500,"filesize":1000}]}' "$id" "$id"
`

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestYtdlpArgsNoPO(t *testing.T) {
	pot := potConfig{}
	args := ytdlpArgs(pot, ytdlpAttempt{Name: "android", ClientArg: "android", Timeout: 30 * time.Second}, "abc123XYZ_-")
	joined := strings.Join(args, " ")
	for _, banned := range []string{"--plugin-dirs", "bgutilscript", "--js-runtimes"} {
		if strings.Contains(joined, banned) {
			t.Errorf("no-PO args must not contain %q: %v", banned, args)
		}
	}
	if !containsArg(args, "youtube:player_client=android") {
		t.Errorf("expected player_client arg: %v", args)
	}
	if args[len(args)-1] != "https://www.youtube.com/watch?v=abc123XYZ_-" {
		t.Errorf("last arg should be the watch URL: %v", args)
	}
}

func TestYtdlpArgsWithPO(t *testing.T) {
	pot := potConfig{PluginDir: "/opt/pot/plugins", ScriptPath: "/opt/pot/server", DenoPath: "/usr/local/bin/deno"}
	if !pot.Enabled() {
		t.Fatal("pot should be enabled with plugin dir + script path")
	}
	args := ytdlpArgs(pot, ytdlpAttempt{Name: "web-pot", ClientArg: "web_safari,mweb,web", Timeout: 120 * time.Second}, "jNQXAC9IVRw")
	for _, want := range []string{
		"--plugin-dirs", "/opt/pot/plugins",
		"--js-runtimes", "deno:/usr/local/bin/deno",
		"youtube:player_client=web_safari,mweb,web",
		"youtubepot-bgutilscript:server_home=/opt/pot/server",
	} {
		if !containsArg(args, want) {
			t.Errorf("PO args missing %q: %v", want, args)
		}
	}
}

func TestYtdlpAttemptsPO(t *testing.T) {
	plain := ytdlpAttemptsFor(potConfig{})
	for _, a := range plain {
		if a.Name == "web-pot" {
			t.Fatal("web-pot attempt must not exist without PO configured")
		}
		if a.Timeout != 30*time.Second {
			t.Errorf("plain attempt %s timeout = %v, want 30s", a.Name, a.Timeout)
		}
	}
	withPO := ytdlpAttemptsFor(potConfig{PluginDir: "/p", ScriptPath: "/s"})
	var potAtt *ytdlpAttempt
	for i, a := range withPO {
		if a.Name == "web-pot" {
			potAtt = &withPO[i]
		}
		if a.Name == "web" && a.Timeout < 60*time.Second {
			t.Errorf("web attempt with PO needs a longer timeout for cold script generation, got %v", a.Timeout)
		}
	}
	if potAtt == nil {
		t.Fatal("web-pot attempt missing with PO configured")
	}
	if potAtt.Timeout < 60*time.Second {
		t.Errorf("web-pot timeout = %v, want >= 60s", potAtt.Timeout)
	}
}

func TestLoadPotConfigEnv(t *testing.T) {
	t.Setenv("YTDLP_PLUGIN_DIR", "/x/plugins")
	t.Setenv("POT_SCRIPT_PATH", "/x/server")
	t.Setenv("DENO_PATH", "/x/deno")
	p := loadPotConfig()
	if p.PluginDir != "/x/plugins" || p.ScriptPath != "/x/server" || p.DenoPath != "/x/deno" {
		t.Errorf("loadPotConfig = %+v", p)
	}
	if (potConfig{PluginDir: "/only"}).Enabled() {
		t.Error("plugin dir alone must not enable PO (script path also required)")
	}
}

func TestYtdlpMaxConcurrentEnv(t *testing.T) {
	t.Setenv("YTDLP_MAX_CONCURRENT", "")
	if got := ytdlpMaxConcurrent(); got != defaultYtdlpMaxConcurrent {
		t.Errorf("default = %d", got)
	}
	t.Setenv("YTDLP_MAX_CONCURRENT", "3")
	if got := ytdlpMaxConcurrent(); got != 3 {
		t.Errorf("env 3 = %d", got)
	}
	for _, bad := range []string{"0", "-1", "9", "abc"} {
		t.Setenv("YTDLP_MAX_CONCURRENT", bad)
		if got := ytdlpMaxConcurrent(); got != defaultYtdlpMaxConcurrent {
			t.Errorf("env %q = %d, want default", bad, got)
		}
	}
}

func TestYtdlpTmpDirOnDiskAndRemoved(t *testing.T) {
	resetYtdlpTestState(t)
	cacheDir := t.TempDir()
	t.Setenv("CACHE_DIR", cacheDir)
	probe := filepath.Join(t.TempDir(), "tmpdir.out")
	t.Setenv("YTDLP_PROBE_OUT", probe)
	script := writeFakeYtdlp(t, `echo "$TMPDIR" > "$YTDLP_PROBE_OUT"
mkdir -p "$TMPDIR/_MEIleftover"
`+fakeJSON)
	t.Setenv("YTDLP_PATH", script)

	d, err := getVideoViaYtdlp(context.Background(), "tmpdirtest01")
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if d.Source != "ytdlp:default" {
		t.Errorf("source = %q", d.Source)
	}
	b, err := os.ReadFile(probe)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(b))
	wantPrefix := filepath.Join(cacheDir, "tmp") + string(os.PathSeparator) + "run-"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Errorf("child TMPDIR = %q, want under %q", got, wantPrefix)
	}
	if _, err := os.Stat(got); !os.IsNotExist(err) {
		t.Errorf("per-attempt TMPDIR %q still exists after attempt", got)
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("leftover entries in cache tmp root: %v", entries)
	}
}

func TestCleanupYtdlpTmp(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("CACHE_DIR", cacheDir)
	root := filepath.Join(cacheDir, "tmp")
	stale := filepath.Join(root, "run-stale", "_MEIold")
	keep := filepath.Join(root, "other", "keep")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanupYtdlpTmp()
	if _, err := os.Stat(filepath.Join(root, "run-stale")); !os.IsNotExist(err) {
		t.Errorf("run-stale not removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("non-run entry touched: %v", err)
	}
}

func TestYtdlpCommandKillsProcessGroup(t *testing.T) {
	t.Setenv("CACHE_DIR", t.TempDir())
	childFile := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv("PGID_CHILD_FILE", childFile)
	script := writeFakeYtdlp(t, `sleep 30 &
echo $! > "$PGID_CHILD_FILE"
wait
`)
	tmpDir, err := ytdlpNewTmpDir()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	cmd := ytdlpCommand(ctx, script, []string{"-j"}, tmpDir)
	if err := cmd.Run(); err == nil {
		t.Fatal("expected timeout error")
	}
	b, err := os.ReadFile(childFile)
	if err != nil {
		t.Fatal(err)
	}
	pid := 0
	for _, r := range strings.TrimSpace(string(b)) {
		if r < '0' || r > '9' {
			t.Fatalf("bad child pid %q", b)
		}
		pid = pid*10 + int(r-'0')
	}
	if pid <= 0 {
		t.Fatalf("bad child pid %q", b)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	dead := false
	for i := 0; i < 40; i++ {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			dead = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !dead {
		t.Errorf("grandchild pid %d survived context kill (process group not killed)", pid)
	}
}

func TestYtdlpSingleflight(t *testing.T) {
	resetYtdlpTestState(t)
	t.Setenv("CACHE_DIR", t.TempDir())
	countFile := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNT_FILE", countFile)
	script := writeFakeYtdlp(t, `echo x >> "$COUNT_FILE"
sleep 0.3
`+fakeJSON)
	t.Setenv("YTDLP_PATH", script)

	type res struct {
		d   *VideoDetails
		err error
	}
	start := make(chan struct{})
	out := make(chan res, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			d, err := getVideoViaYtdlp(ctx, "singleflight01")
			out <- res{d, err}
		}()
	}
	close(start)
	for i := 0; i < 2; i++ {
		r := <-out
		if r.err != nil || r.d == nil {
			t.Fatalf("call %d: %v", i, r.err)
		}
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "x\n"); n != 1 {
		t.Errorf("yt-dlp ran %d times for concurrent same-ID calls, want 1", n)
	}
}

func TestYtdlpNegativeCache(t *testing.T) {
	resetYtdlpTestState(t)
	t.Setenv("CACHE_DIR", t.TempDir())
	countFile := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNT_FILE", countFile)
	script := writeFakeYtdlp(t, `echo x >> "$COUNT_FILE"
echo "ERROR: Private video" >&2
exit 1
`)
	t.Setenv("YTDLP_PATH", script)

	if _, err := getVideoViaYtdlp(context.Background(), "negcache01"); err == nil {
		t.Fatal("expected failure")
	}
	first, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	nFirst := strings.Count(string(first), "x\n")
	if nFirst == 0 {
		t.Fatal("yt-dlp never ran")
	}
	if _, err := getVideoViaYtdlp(context.Background(), "negcache01"); err == nil {
		t.Fatal("expected cached failure")
	} else if !strings.Contains(err.Error(), string(ClassPrivate)) {
		t.Errorf("cached error lost class: %v", err)
	}
	second, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(second), "x\n"); n != nFirst {
		t.Errorf("negative cache miss: runs went %d -> %d", nFirst, n)
	}
}

func TestYtdlpConcurrencyCap(t *testing.T) {
	resetYtdlpTestState(t)
	ytdlpSem = make(chan struct{}, 1)
	t.Setenv("CACHE_DIR", t.TempDir())
	lockDir := filepath.Join(t.TempDir(), "lock")
	overlapFile := filepath.Join(t.TempDir(), "overlap")
	t.Setenv("LOCK_DIR", lockDir)
	t.Setenv("OVERLAP_FILE", overlapFile)
	script := writeFakeYtdlp(t, `if ! mkdir "$LOCK_DIR" 2>/dev/null; then echo overlap >> "$OVERLAP_FILE"; fi
sleep 0.25
rmdir "$LOCK_DIR" 2>/dev/null
`+fakeJSON)
	t.Setenv("YTDLP_PATH", script)

	errs := make(chan error, 2)
	for _, id := range []string{"capone00001", "captwo00002"} {
		go func(id string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := getVideoViaYtdlp(ctx, id)
			errs <- err
		}(id)
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if b, err := os.ReadFile(overlapFile); err == nil && len(b) > 0 {
		t.Errorf("concurrent yt-dlp chains overlapped despite cap 1: %q", b)
	}
}

func TestYtdlpRequestDeadlineBoundsAttempt(t *testing.T) {
	resetYtdlpTestState(t)
	t.Setenv("CACHE_DIR", t.TempDir())
	script := writeFakeYtdlp(t, `sleep 30
`)
	t.Setenv("YTDLP_PATH", script)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := getVideoViaYtdlp(ctx, "deadline01")
	if err == nil {
		t.Fatal("expected failure")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("request deadline did not bound the chain: took %s", time.Since(start))
	}
	if !strings.Contains(err.Error(), string(ClassTimeout)) {
		t.Errorf("deadline error not classified timeout: %v", err)
	}
}
