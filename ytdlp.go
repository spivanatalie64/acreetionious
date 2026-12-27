package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// --- yt-dlp extraction backstop ---
//
// Tier 2 of GetVideo (after the Innertube chain, before the optional
// Invidious-API fallback). yt-dlp is a server-side RUNTIME dependency,
// not bundled into this binary: it is exec'd on demand only (no daemon),
// with a hard per-attempt timeout, and its JSON is parsed into the same
// VideoDetails/Format structs the Innertube path produces, so the
// background-cache-download -> play -> dispose machinery is unchanged.
//
// Binary path: env YTDLP_PATH, else "yt-dlp" from PATH.

// VideoClass is the honest failure classification surfaced to users:
// "any video" means any video YouTube serves publicly without an
// account. Content outside that class gets named, not a generic error.
type VideoClass string

const (
	ClassBotCheck    VideoClass = "login-required (YouTube bot check)"
	ClassLogin       VideoClass = "login-required"
	ClassAgeGate     VideoClass = "age-gate (login required to verify age)"
	ClassPrivate     VideoClass = "private"
	ClassPaid        VideoClass = "paid / members-only"
	ClassUnavailable VideoClass = "unavailable / removed"
	ClassTimeout     VideoClass = "timeout (yt-dlp)"
	ClassUnknown     VideoClass = "unavailable"
)

type ClassifiedError struct {
	Class VideoClass
	Msg   string
}

func (e *ClassifiedError) Error() string {
	return fmt.Sprintf("%s: %s", e.Class, e.Msg)
}

// classifyYtdlpError maps yt-dlp / YouTube error text to a VideoClass.
func classifyYtdlpError(text string) VideoClass {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "not a bot") || strings.Contains(t, "confirm you’re not a bot") || strings.Contains(t, "confirm you're not a bot"):
		return ClassBotCheck
	case strings.Contains(t, "private video") || strings.Contains(t, "this video is private"):
		return ClassPrivate
	case strings.Contains(t, "members-only") || strings.Contains(t, "members only") || strings.Contains(t, "join this channel"):
		return ClassPaid
	case strings.Contains(t, "age") && (strings.Contains(t, "inappropriate") || strings.Contains(t, "confirm your age") || strings.Contains(t, "age-restricted") || strings.Contains(t, "sign in to confirm your age")):
		return ClassAgeGate
	case strings.Contains(t, "sign in") || strings.Contains(t, "login") || strings.Contains(t, "cookies"):
		return ClassLogin
	case strings.Contains(t, "no longer available") || strings.Contains(t, "removed") || strings.Contains(t, "account associated with this video has been terminated"):
		return ClassUnavailable
	case strings.Contains(t, "timed out") || strings.Contains(t, "timeout"):
		return ClassTimeout
	default:
		return ClassUnknown
	}
}

// classifyPlayability maps an Innertube playability status+reason too.
func classifyPlayability(status, reason string) VideoClass {
	r := strings.ToLower(reason)
	switch {
	case status == "LOGIN_REQUIRED" && strings.Contains(r, "bot"):
		return ClassBotCheck
	case status == "LOGIN_REQUIRED" && strings.Contains(r, "age"):
		return ClassAgeGate
	case status == "LOGIN_REQUIRED":
		return ClassLogin
	case strings.Contains(r, "private"):
		return ClassPrivate
	case strings.Contains(r, "members") || strings.Contains(r, "paid"):
		return ClassPaid
	default:
		return ClassUnknown
	}
}

func ytdlpPath() string {
	if p := os.Getenv("YTDLP_PATH"); p != "" {
		return p
	}
	return "yt-dlp"
}

// --- extraction cache (successful results only, short TTL) ---
type ytdlpCacheEntry struct {
	d   *VideoDetails
	exp time.Time
}

var ytdlpCache = struct {
	sync.Mutex
	m map[string]ytdlpCacheEntry
}{m: map[string]ytdlpCacheEntry{}}

const ytdlpCacheTTL = 10 * time.Minute

// A failed extraction is remembered for a couple of minutes. Health probes
// (and impatient reloads) hit the same bot-walled video every few seconds;
// without this the whole yt-dlp client rotation restarts right after the
// previous attempt gets killed. Short enough that a transient wall clears
// on its own, long enough to break the spawn loop.
const ytdlpFailTTL = 2 * time.Minute

func ytdlpCacheGet(id string) (*VideoDetails, bool) {
	ytdlpCache.Lock()
	defer ytdlpCache.Unlock()
	e, ok := ytdlpCache.m[id]
	if !ok || time.Now().After(e.exp) {
		return nil, false
	}
	return e.d, true
}

func ytdlpCachePut(id string, d *VideoDetails) {
	ytdlpCache.Lock()
	defer ytdlpCache.Unlock()
	if len(ytdlpCache.m) > 200 {
		ytdlpCache.m = map[string]ytdlpCacheEntry{}
	}
	ytdlpCache.m[id] = ytdlpCacheEntry{d, time.Now().Add(ytdlpCacheTTL)}
}

// --- negative cache (completed failures only, short TTL) ---
type ytdlpFailEntry struct {
	err error
	exp time.Time
}

var ytdlpFail = struct {
	sync.Mutex
	m map[string]ytdlpFailEntry
}{m: map[string]ytdlpFailEntry{}}

func ytdlpFailGet(id string) (error, bool) {
	ytdlpFail.Lock()
	defer ytdlpFail.Unlock()
	e, ok := ytdlpFail.m[id]
	if !ok || time.Now().After(e.exp) {
		if ok {
			delete(ytdlpFail.m, id)
		}
		return nil, false
	}
	return e.err, true
}

func ytdlpFailPut(id string, err error) {
	ytdlpFail.Lock()
	defer ytdlpFail.Unlock()
	if len(ytdlpFail.m) > 200 {
		ytdlpFail.m = map[string]ytdlpFailEntry{}
	}
	ytdlpFail.m[id] = ytdlpFailEntry{err: err, exp: time.Now().Add(ytdlpFailTTL)}
}

// ytdlpJSON is the subset of `yt-dlp -j` output we consume.
type ytdlpJSON struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Channel     string `json:"channel"`
	ChannelID   string `json:"channel_id"`
	Uploader    string `json:"uploader"`
	Description string `json:"description"`
	Duration    int    `json:"duration"`
	ViewCount   int64  `json:"view_count"`
	Formats     []struct {
		FormatID       string  `json:"format_id"`
		URL            string  `json:"url"`
		Ext            string  `json:"ext"`
		VCodec         string  `json:"vcodec"`
		ACodec         string  `json:"acodec"`
		Height         int     `json:"height"`
		Width          int     `json:"width"`
		Tbr            float64 `json:"tbr"`
		Filesize       int64   `json:"filesize"`
		FilesizeApprox int64   `json:"filesize_approx"`
	} `json:"formats"`
}

// parseYtdlpJSON converts yt-dlp -j output into VideoDetails.
// Muxed = has both video and audio codecs and a direct URL; the cache
// player prefers itag 18, then the best muxed mp4 at <=720p, matching
// the -f "18/best[ext=mp4][height<=720]/best" intent at selection time.
func parseYtdlpJSON(data []byte) (*VideoDetails, error) {
	var j ytdlpJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, err
	}
	if j.ID == "" {
		return nil, fmt.Errorf("yt-dlp output had no id")
	}
	d := &VideoDetails{}
	d.ID = j.ID
	d.Title = j.Title
	d.Author = j.Channel
	if d.Author == "" {
		d.Author = j.Uploader
	}
	d.AuthorID = j.ChannelID
	d.Description = j.Description
	d.LengthSeconds = j.Duration
	d.ViewCount = j.ViewCount
	d.Type = "video"
	d.Thumbnail = "https://i.ytimg.com/vi/" + j.ID + "/hqdefault.jpg"
	for _, f := range j.Formats {
		if f.URL == "" || f.VCodec == "none" && f.ACodec == "none" {
			continue
		}
		itag, _ := strconv.Atoi(f.FormatID)
		size := f.Filesize
		if size == 0 {
			size = f.FilesizeApprox
		}
		mime := "video/" + f.Ext
		if f.Ext == "m4a" || f.ACodec != "none" && f.VCodec == "none" {
			mime = "audio/" + f.Ext
		}
		fm := Format{
			Itag: itag, URL: f.URL, MimeType: mime,
			Bitrate: int64(f.Tbr * 1000), Width: f.Width, Height: f.Height,
		}
		if size > 0 {
			fm.ContentLen = strconv.FormatInt(size, 10)
		}
		if f.Height > 0 {
			fm.QualityLabel = strconv.Itoa(f.Height) + "p"
		}
		if f.VCodec != "none" && f.ACodec != "none" {
			d.Formats = append(d.Formats, fm)
		} else {
			d.Adaptive = append(d.Adaptive, fm)
		}
	}
	// Prefer itag 18 first among muxed, then best height <=720 mp4:
	// reorder so BestMuxed's height rule still lands on a sane file —
	// BestMuxed picks max height, so trim muxed set to <=720p when a
	// <=720p option exists (keeps cache files small, per design).
	var le720, hi []Format
	for _, f := range d.Formats {
		if f.Height <= 720 {
			le720 = append(le720, f)
		} else {
			hi = append(hi, f)
		}
	}
	if len(le720) > 0 {
		d.Formats = le720
	} else if len(hi) > 0 {
		d.Formats = hi
	}
	// itag 18 first (BestMuxed keeps the first max-height entry on ties
	// only if heights equal; explicit sort: stable partition itag18 up).
	for i, f := range d.Formats {
		if f.Itag == 18 && i != 0 {
			d.Formats = append([]Format{f}, append(d.Formats[:i], d.Formats[i+1:]...)...)
			break
		}
	}
	return d, nil
}

// --- bgutil PO Token provider (optional, script mode) ---
//
// When configured, every yt-dlp invocation also loads the bgutil
// PO Token provider plugin (Brainicism/bgutil-ytdlp-pot-provider) in
// SCRIPT mode: no persistent server; yt-dlp spawns the provider's
// generate_once.ts under Deno on demand when a client flow requests a
// PO token, and the token is cached on disk by the script (TTL 6h).
// Deno on PATH (or DENO_PATH) additionally enables yt-dlp's own
// built-in JS-challenge solver (jsc:deno), which some clients need
// for signature/nsig challenges.
//
// Configuration (all optional; absent = tier behaves as before and
// logs once that PO is unavailable):
//
//	YTDLP_PLUGIN_DIR  dir containing bgutil-ytdlp-pot-provider.zip
//	                  (passed to yt-dlp via --plugin-dirs)
//	POT_SCRIPT_PATH   bgutil provider's `server` directory
//	                  (passed as youtubepot-bgutilscript:server_home)
//	DENO_PATH         explicit deno binary (passed via
//	                  --js-runtimes deno:<path> so both the bgutil
//	                  script provider and yt-dlp's jsc solver find it
//	                  under systemd's minimal PATH)
//
// Honest scope (provider's own docs): a PO token does NOT bypass
// IP-based login restrictions — on a bot-walled datacenter IP the
// player stage can still return LOGIN_REQUIRED before any PO step is
// reached, and the provider notes cookies are additionally needed
// there. What PO does fix is token gating (GVS/player contexts) once
// the player stage passes. See docs/PO_TOKEN.md for proof results.
type potConfig struct {
	PluginDir  string
	ScriptPath string
	DenoPath   string
}

func (p potConfig) Enabled() bool { return p.PluginDir != "" && p.ScriptPath != "" }

func loadPotConfig() potConfig {
	return potConfig{
		PluginDir:  os.Getenv("YTDLP_PLUGIN_DIR"),
		ScriptPath: os.Getenv("POT_SCRIPT_PATH"),
		DenoPath:   os.Getenv("DENO_PATH"),
	}
}

var potLogOnce sync.Once

func (p potConfig) logStatus() {
	potLogOnce.Do(func() {
		if p.Enabled() {
			deno := p.DenoPath
			if deno == "" {
				deno, _ = exec.LookPath("deno")
			}
			node, _ := exec.LookPath("node")
			log.Printf("ytdlp PO provider: bgutil script mode enabled (plugin dir %s, server_home %s, deno=%q node=%q)",
				p.PluginDir, p.ScriptPath, deno, node)
		} else {
			log.Printf("ytdlp PO provider: UNAVAILABLE (YTDLP_PLUGIN_DIR/POT_SCRIPT_PATH unset) — bot-wall mitigation reduced to plain yt-dlp")
		}
	})
}

// ytdlpAttempt is one yt-dlp invocation shape: a player_client
// extractor arg ("" = yt-dlp default client set) plus a wall-clock
// timeout. PO attempts get a much longer timeout because a cold
// bgutil script spawn (Deno startup + Botguard round) can take
// well over the plain-attempt budget on a slow network path.
type ytdlpAttempt struct {
	Name      string
	ClientArg string // value for youtube:player_client=, "" = default
	Timeout   time.Duration
}

func ytdlpAttemptsFor(pot potConfig) []ytdlpAttempt {
	const plain = 30 * time.Second
	atts := []ytdlpAttempt{
		{"default", "", plain},
		{"android", "android", plain},
		{"ios", "ios", plain},
		{"web", "web", plain},
		{"tv", "tv", plain},
	}
	if pot.Enabled() {
		// Web-family flows are the ones that request bgutil GVS PO
		// tokens; give them room for a cold script generation.
		atts[3].Timeout = 120 * time.Second
		atts = append(atts, ytdlpAttempt{"web-pot", "web_safari,mweb,web", 120 * time.Second})
	}
	return atts
}

// ytdlpArgs builds the full argv (after the binary) for one attempt.
func ytdlpArgs(pot potConfig, att ytdlpAttempt, id string) []string {
	args := []string{"-j", "--no-playlist", "--no-warnings"}
	if p := upstreamProxy(); p != "" {
		// Same fail-closed proxy as the Go side (proxy.go): when the
		// VPN proxy is down, yt-dlp fails instead of egressing direct.
		args = append(args, "--proxy", p)
	}
	if pot.PluginDir != "" {
		args = append(args, "--plugin-dirs", pot.PluginDir)
	}
	if pot.DenoPath != "" {
		args = append(args, "--js-runtimes", "deno:"+pot.DenoPath)
	}
	if att.ClientArg != "" {
		args = append(args, "--extractor-args", "youtube:player_client="+att.ClientArg)
	}
	if pot.ScriptPath != "" {
		args = append(args, "--extractor-args", "youtubepot-bgutilscript:server_home="+pot.ScriptPath)
	}
	return append(args, "https://www.youtube.com/watch?v="+id)
}

// --- bound yt-dlp children: temp files, process groups, concurrency ---
//
// Why: the official yt-dlp binary is a PyInstaller one-file build. Every
// exec unpacks its _MEI* payload (tens of MB) into $TMPDIR and only
// removes it on a clean exit; SIGKILL at the attempt timeout leaves it.
// Under the unit's PrivateTmp=true that tree is tmpfs shmem, swapped into
// zram and charged to the service cgroup. When clear-swap.timer runs
// swapoff hourly, the swap-in charge hits MemoryMax and the kernel memcg
// OOM killer kills yt-dlp / Deno / acreetionious (usiso 2026-12-27: 802
// orphaned _MEI dirs, ~15 GB in private /tmp, NRestarts=45). So:
//   - TMPDIR/TEMP/TMP for every attempt point at a per-attempt dir on
//     the disk-backed cache dir, removed after the attempt in all cases.
//   - each attempt is its own process group; cancel/timeout kills the
//     group so Deno/ffmpeg children cannot outlive yt-dlp.
//   - a semaphore caps concurrent chains, and one chain per video ID is
//     shared by concurrent callers; failures get a short negative cache.

const defaultYtdlpMaxConcurrent = 2

// ytdlpMaxConcurrent reads YTDLP_MAX_CONCURRENT once for the semaphore.
// Valid range 1..8: enough to saturate a small box, never enough to blow
// the unit's MemoryMax=512M with PyInstaller + Deno children.
func ytdlpMaxConcurrent() int {
	if v := strings.TrimSpace(os.Getenv("YTDLP_MAX_CONCURRENT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 8 {
			return n
		}
	}
	return defaultYtdlpMaxConcurrent
}

var ytdlpSem = make(chan struct{}, ytdlpMaxConcurrent())

type ytdlpCall struct {
	done chan struct{}
	d    *VideoDetails
	err  error
}

var ytdlpInflight = struct {
	sync.Mutex
	m map[string]*ytdlpCall
}{m: map[string]*ytdlpCall{}}

// ytdlpTmpRoot is deliberately under CACHE_DIR (disk), not /tmp.
func ytdlpTmpRoot() string {
	cacheDir := os.Getenv("CACHE_DIR")
	if cacheDir == "" {
		cacheDir = "/var/cache/acreetionious"
	}
	return filepath.Join(cacheDir, "tmp")
}

// cleanupYtdlpTmp removes run-* dirs left by a previous process that was
// killed before its own cleanup ran. Called once at startup while no
// extraction is in flight; only touches the app-owned tmp root.
func cleanupYtdlpTmp() {
	entries, err := os.ReadDir(ytdlpTmpRoot())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "run-") {
			_ = os.RemoveAll(filepath.Join(ytdlpTmpRoot(), e.Name()))
		}
	}
}

func ytdlpNewTmpDir() (string, error) {
	root := ytdlpTmpRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, "run-")
}

// setEnvKV replaces key in a copy of environ. It must replace rather than
// append: libc getenv returns the first match, and systemd may already
// have set TMPDIR for the service.
func setEnvKV(environ []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+value)
}

func ytdlpCommand(ctx context.Context, bin string, args []string, tmpDir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	env := os.Environ()
	for _, k := range []string{"TMPDIR", "TEMP", "TMP"} {
		env = setEnvKV(env, k, tmpDir)
	}
	cmd.Env = env
	// Setpgid makes the child the leader of a new process group; killing
	// -pid then takes its children (Deno from the PO provider, ffmpeg)
	// with it. Without this only yt-dlp died and the children kept
	// running and holding cgroup memory.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	// A grandchild that escaped the group must not wedge cmd.Run on its
	// inherited stdout/stderr forever after the context fires.
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// cacheYtdlpFailure decides whether a failed extraction may be remembered.
// A caller disconnect (context.Canceled) says nothing about upstream, so
// it is not cached; deadlines and upstream failures are.
func cacheYtdlpFailure(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
		return false
	}
	return true
}

func getVideoViaYtdlp(ctx context.Context, id string) (*VideoDetails, error) {
	if d, ok := ytdlpCacheGet(id); ok {
		log.Printf("ytdlp id=%s extraction cache hit (source=%s)", id, d.Source)
		return d, nil
	}
	if err, ok := ytdlpFailGet(id); ok {
		log.Printf("ytdlp id=%s negative cache hit: %v", id, err)
		return nil, err
	}
	bin := ytdlpPath()
	if _, err := exec.LookPath(bin); err != nil {
		return nil, fmt.Errorf("yt-dlp not available at %q: %v", bin, err)
	}

	// Share one in-flight extraction per video ID. Concurrent watch/API
	// requests for the same bot-walled ID must not each start a rotation.
	ytdlpInflight.Lock()
	if c, ok := ytdlpInflight.m[id]; ok {
		ytdlpInflight.Unlock()
		select {
		case <-c.done:
			return c.d, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c := &ytdlpCall{done: make(chan struct{})}
	ytdlpInflight.m[id] = c
	ytdlpInflight.Unlock()
	defer func() {
		ytdlpInflight.Lock()
		delete(ytdlpInflight.m, id)
		ytdlpInflight.Unlock()
		close(c.done)
	}()

	d, err := runYtdlpChain(ctx, bin, id)
	if err == nil {
		ytdlpCachePut(id, d)
	} else if cacheYtdlpFailure(ctx, err) {
		ytdlpFailPut(id, err)
	}
	c.d, c.err = d, err
	return d, err
}

// runYtdlpChain walks the player-client rotation under one semaphore
// slot, respecting the caller's context so a cancelled request stops the
// chain instead of continuing with context.Background().
func runYtdlpChain(ctx context.Context, bin, id string) (*VideoDetails, error) {
	select {
	case ytdlpSem <- struct{}{}:
		defer func() { <-ytdlpSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	pot := loadPotConfig()
	pot.logStatus()
	var lastErr error
	for _, att := range ytdlpAttemptsFor(pot) {
		if ctx.Err() != nil {
			break
		}
		tmpDir, terr := ytdlpNewTmpDir()
		if terr != nil {
			log.Printf("ytdlp id=%s client=%s temp dir failed: %v", id, att.Name, terr)
			return nil, fmt.Errorf("yt-dlp temp dir: %w", terr)
		}
		actx, acancel := context.WithTimeout(ctx, att.Timeout)
		cmd := ytdlpCommand(actx, bin, ytdlpArgs(pot, att, id), tmpDir)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		timedOut := errors.Is(actx.Err(), context.DeadlineExceeded)
		acancel()
		_ = os.RemoveAll(tmpDir) // even when yt-dlp was killed and left _MEI*

		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			if ctx.Err() == context.Canceled {
				log.Printf("ytdlp id=%s client=%s canceled by caller", id, att.Name)
				return nil, ctx.Err()
			}
			cls := classifyYtdlpError(msg)
			if timedOut && cls == ClassUnknown {
				cls = ClassTimeout
				// "signal: killed" alone tells nobody anything useful.
				if msg == err.Error() {
					if ctx.Err() == context.DeadlineExceeded {
						msg = "request deadline reached during a yt-dlp attempt"
					} else {
						msg = fmt.Sprintf("yt-dlp attempt timed out after %s", att.Timeout)
					}
				}
			}
			log.Printf("ytdlp id=%s client=%s failed class=%s err=%s", id, att.Name, cls, firstLine(msg))
			lastErr = &ClassifiedError{Class: cls, Msg: firstLine(msg)}
			continue
		}
		d, perr := parseYtdlpJSON([]byte(stdout.String()))
		if perr != nil {
			log.Printf("ytdlp id=%s client=%s parse error: %v", id, att.Name, perr)
			lastErr = perr
			continue
		}
		if len(d.Formats) == 0 && len(d.Adaptive) == 0 {
			log.Printf("ytdlp id=%s client=%s returned no formats with URLs", id, att.Name)
			lastErr = fmt.Errorf("yt-dlp client %s: no formats", att.Name)
			continue
		}
		d.Source = "ytdlp:" + att.Name
		log.Printf("ytdlp id=%s client=%s ok muxed=%d adaptive=%d", id, att.Name, len(d.Formats), len(d.Adaptive))
		return d, nil
	}
	if lastErr == nil {
		lastErr = &ClassifiedError{Class: ClassTimeout, Msg: "request budget exhausted before a yt-dlp attempt ran"}
	}
	return nil, lastErr
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
