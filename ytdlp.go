package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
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

// ytdlpAttempts: default extractor first, then single-client rotations.
var ytdlpAttempts = []struct {
	Name string
	Args []string
}{
	{"default", nil},
	{"android", []string{"--extractor-args", "youtube:player_client=android"}},
	{"ios", []string{"--extractor-args", "youtube:player_client=ios"}},
	{"web", []string{"--extractor-args", "youtube:player_client=web"}},
	{"tv", []string{"--extractor-args", "youtube:player_client=tv"}},
}

const ytdlpAttemptTimeout = 30 * time.Second

func getVideoViaYtdlp(id string) (*VideoDetails, error) {
	if d, ok := ytdlpCacheGet(id); ok {
		log.Printf("ytdlp id=%s extraction cache hit (source=%s)", id, d.Source)
		return d, nil
	}
	bin := ytdlpPath()
	if _, err := exec.LookPath(bin); err != nil {
		return nil, fmt.Errorf("yt-dlp not available at %q: %v", bin, err)
	}
	var lastErr error
	for _, att := range ytdlpAttempts {
		ctx, cancel := context.WithTimeout(context.Background(), ytdlpAttemptTimeout)
		args := []string{"-j", "--no-playlist", "--no-warnings"}
		args = append(args, att.Args...)
		args = append(args, "https://www.youtube.com/watch?v="+id)
		cmd := exec.CommandContext(ctx, bin, args...)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		cancel()
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			cls := classifyYtdlpError(msg)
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
		ytdlpCachePut(id, d)
		log.Printf("ytdlp id=%s client=%s ok muxed=%d adaptive=%d", id, att.Name, len(d.Formats), len(d.Adaptive))
		return d, nil
	}
	return nil, lastErr
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
