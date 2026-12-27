package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Public Innertube API key used by the youtube.com web client (same key
// embedded in every youtube.com page load; not a private credential).
const innertubeKey = "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8"

var httpClient = &http.Client{Timeout: 15 * time.Second}

// downloadHTTPClient has no total timeout: streaming/downloading a full
// video legitimately takes longer than an API call. Cancellation is via
// the request context instead.
var downloadHTTPClient = &http.Client{}

type Video struct {
	ID            string `json:"videoId"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	AuthorID      string `json:"authorId"`
	LengthSeconds int    `json:"lengthSeconds"`
	ViewCount     int64  `json:"viewCount"`
	ViewCountText string `json:"viewCountText,omitempty"`
	PublishedText string `json:"publishedText,omitempty"`
	Description   string `json:"description,omitempty"`
	Thumbnail     string `json:"thumbnail,omitempty"`
	Type          string `json:"type"`
}

type Format struct {
	Itag         int    `json:"itag"`
	URL          string `json:"url"`
	MimeType     string `json:"mimeType"`
	QualityLabel string `json:"qualityLabel,omitempty"`
	Quality      string `json:"quality,omitempty"`
	Bitrate      int64  `json:"bitrate,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	ContentLen   string `json:"contentLength,omitempty"`
	AudioQuality string `json:"audioQuality,omitempty"`
}

type VideoDetails struct {
	Video
	Description string
	Formats     []Format // muxed (audio+video)
	Adaptive    []Format
	Related     []Video
	// Source records which engine/client produced this result, e.g.
	// "innertube:ANDROID", "ytdlp:android", "invidious-fallback".
	// Used for per-request logging/diagnosis; not part of the API shape.
	Source string `json:"-"`
}

// --- generic JSON helpers ---

func textOf(v interface{}) string {
	m, ok := v.(map[string]interface{})
	if !ok {
		return ""
	}
	if s, ok := m["simpleText"].(string); ok {
		return s
	}
	if runs, ok := m["runs"].([]interface{}); ok {
		var b strings.Builder
		for _, r := range runs {
			if rm, ok := r.(map[string]interface{}); ok {
				if t, ok := rm["text"].(string); ok {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	}
	return ""
}

func parseCount(s string) int64 {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, " views", "")
	s = strings.ReplaceAll(s, " view", "")
	mult := int64(1)
	if strings.HasSuffix(s, "K") {
		mult = 1000
		s = strings.TrimSuffix(s, "K")
	} else if strings.HasSuffix(s, "M") {
		mult = 1000000
		s = strings.TrimSuffix(s, "M")
	} else if strings.HasSuffix(s, "B") {
		mult = 1000000000
		s = strings.TrimSuffix(s, "B")
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return int64(f * float64(mult))
}

func parseDuration(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	total := 0
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0
		}
		total = total*60 + n
	}
	if len(parts) == 0 {
		return 0
	}
	return total
}

func bestThumb(thumbs []interface{}) string {
	best := ""
	bestW := -1
	for _, t := range thumbs {
		m, ok := t.(map[string]interface{})
		if !ok {
			continue
		}
		url, _ := m["url"].(string)
		w := 0
		if wf, ok := m["width"].(float64); ok {
			w = int(wf)
		}
		if url != "" && w >= bestW {
			best, bestW = url, w
		}
	}
	return best
}

func videoFromRenderer(vr map[string]interface{}) (Video, bool) {
	id, _ := vr["videoId"].(string)
	if id == "" {
		return Video{}, false
	}
	v := Video{ID: id, Type: "video"}
	v.Title = textOf(vr["title"])
	if thumb, ok := vr["thumbnail"].(map[string]interface{}); ok {
		if arr, ok := thumb["thumbnails"].([]interface{}); ok {
			v.Thumbnail = bestThumb(arr)
		}
	}
	v.Author = textOf(vr["ownerText"])
	if v.Author == "" {
		v.Author = textOf(vr["longBylineText"])
	}
	if v.Author == "" {
		v.Author = textOf(vr["shortBylineText"])
	}
	// author id from byline navigation endpoint
	for _, key := range []string{"ownerText", "longBylineText", "shortBylineText"} {
		if m, ok := vr[key].(map[string]interface{}); ok {
			if runs, ok := m["runs"].([]interface{}); ok && len(runs) > 0 {
				if rm, ok := runs[0].(map[string]interface{}); ok {
					if nav, ok := rm["navigationEndpoint"].(map[string]interface{}); ok {
						if browse, ok := nav["browseEndpoint"].(map[string]interface{}); ok {
							v.AuthorID, _ = browse["browseId"].(string)
						}
					}
				}
			}
		}
		if v.AuthorID != "" {
			break
		}
	}
	v.PublishedText = textOf(vr["publishedTimeText"])
	v.ViewCountText = textOf(vr["viewCountText"])
	v.ViewCount = parseCount(v.ViewCountText)
	if lt, ok := vr["lengthText"]; ok {
		v.LengthSeconds = parseDuration(textOf(lt))
	}
	return v, true
}

func videoFromLockup(m map[string]interface{}) (Video, bool) {
	id, _ := m["contentId"].(string)
	if id == "" {
		return Video{}, false
	}
	if ct, _ := m["contentType"].(string); ct != "" && ct != "LOCKUP_CONTENT_TYPE_VIDEO" {
		return Video{}, false
	}
	v := Video{ID: id, Type: "video", Thumbnail: "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"}
	if md, ok := m["metadata"].(map[string]interface{}); ok {
		if lm, ok := md["lockupMetadataViewModel"].(map[string]interface{}); ok {
			if title, ok := lm["title"].(map[string]interface{}); ok {
				v.Title, _ = title["content"].(string)
			}
		}
	}
	if ci, ok := m["contentImage"].(map[string]interface{}); ok {
		if tv, ok := ci["thumbnailViewModel"].(map[string]interface{}); ok {
			if img, ok := tv["image"].(map[string]interface{}); ok {
				if srcs, ok := img["sources"].([]interface{}); ok {
					if u := bestThumb(srcs); u != "" {
						v.Thumbnail = u
					}
				}
			}
		}
	}
	if v.Title == "" {
		return Video{}, false
	}
	return v, true
}

// walkJSON recursively visits every map in a decoded JSON tree.
func walkJSON(v interface{}, fn func(map[string]interface{})) {
	switch t := v.(type) {
	case map[string]interface{}:
		fn(t)
		for _, val := range t {
			walkJSON(val, fn)
		}
	case []interface{}:
		for _, e := range t {
			walkJSON(e, fn)
		}
	}
}

// ParseSearchResponse parses an Innertube search response (or a
// ytInitialData object, which shares the renderer tree).
func ParseSearchResponse(data []byte) ([]Video, error) {
	var root interface{}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Video
	walkJSON(root, func(m map[string]interface{}) {
		if vr, ok := m["videoRenderer"].(map[string]interface{}); ok {
			if v, ok := videoFromRenderer(vr); ok && !seen[v.ID] {
				seen[v.ID] = true
				out = append(out, v)
			}
		}
		if lv, ok := m["lockupViewModel"].(map[string]interface{}); ok {
			if v, ok := videoFromLockup(lv); ok && !seen[v.ID] {
				seen[v.ID] = true
				out = append(out, v)
			}
		}
		if vr, ok := m["compactVideoRenderer"].(map[string]interface{}); ok {
			if v, ok := videoFromRenderer(vr); ok && !seen[v.ID] {
				seen[v.ID] = true
				out = append(out, v)
			}
		}
	})
	return out, nil
}

// ParseYTInitialData extracts ytInitialData JSON from a youtube.com HTML page.
func ParseYTInitialData(html []byte) ([]byte, error) {
	marker := []byte("ytInitialData = ")
	idx := bytes.Index(html, marker)
	if idx < 0 {
		marker = []byte("ytInitialData=")
		idx = bytes.Index(html, marker)
		if idx < 0 {
			return nil, fmt.Errorf("ytInitialData not found")
		}
	}
	start := idx + len(marker)
	// JSON object starts at first '{'
	brace := bytes.IndexByte(html[start:], '{')
	if brace < 0 {
		return nil, fmt.Errorf("ytInitialData object not found")
	}
	start += brace
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(html); i++ {
		c := html[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return html[start : i+1], nil
			}
		}
	}
	return nil, fmt.Errorf("unterminated ytInitialData")
}

type playerResponse struct {
	VideoDetails struct {
		VideoID          string `json:"videoId"`
		Title            string `json:"title"`
		LengthSeconds    string `json:"lengthSeconds"`
		ChannelID        string `json:"channelId"`
		ShortDescription string `json:"shortDescription"`
		Author           string `json:"author"`
		ViewCount        string `json:"viewCount"`
	} `json:"videoDetails"`
	StreamingData struct {
		Formats         []Format `json:"formats"`
		AdaptiveFormats []Format `json:"adaptiveFormats"`
		ExpiresIn       string   `json:"expiresInSeconds"`
	} `json:"streamingData"`
	PlayabilityStatus struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"playabilityStatus"`
}

// ParsePlayerResponse parses an Innertube player response.
func ParsePlayerResponse(data []byte) (*VideoDetails, error) {
	var pr playerResponse
	if err := json.Unmarshal(data, &pr); err != nil {
		return nil, err
	}
	if pr.PlayabilityStatus.Status != "" && pr.PlayabilityStatus.Status != "OK" {
		return nil, fmt.Errorf("playability %s: %s", pr.PlayabilityStatus.Status, pr.PlayabilityStatus.Reason)
	}
	d := &VideoDetails{}
	d.ID = pr.VideoDetails.VideoID
	d.Title = pr.VideoDetails.Title
	d.Author = pr.VideoDetails.Author
	d.AuthorID = pr.VideoDetails.ChannelID
	d.Description = pr.VideoDetails.ShortDescription
	d.LengthSeconds, _ = strconv.Atoi(pr.VideoDetails.LengthSeconds)
	d.ViewCount, _ = strconv.ParseInt(pr.VideoDetails.ViewCount, 10, 64)
	d.Type = "video"
	d.Thumbnail = "https://i.ytimg.com/vi/" + d.ID + "/hqdefault.jpg"
	d.Formats = pr.StreamingData.Formats
	d.Adaptive = pr.StreamingData.AdaptiveFormats
	// Related: second pass over raw tree for compactVideoRenderer, if present.
	var root interface{}
	if err := json.Unmarshal(data, &root); err == nil {
		seen := map[string]bool{d.ID: true}
		walkJSON(root, func(m map[string]interface{}) {
			if lv, ok := m["lockupViewModel"].(map[string]interface{}); ok {
				if v, ok := videoFromLockup(lv); ok && !seen[v.ID] {
					seen[v.ID] = true
					d.Related = append(d.Related, v)
				}
			}
			if vr, ok := m["compactVideoRenderer"].(map[string]interface{}); ok {
				if v, ok := videoFromRenderer(vr); ok && !seen[v.ID] {
					seen[v.ID] = true
					d.Related = append(d.Related, v)
				}
			}
		})
	}
	return d, nil
}

// BestMuxed picks the highest-height muxed format with a direct URL.
func (d *VideoDetails) BestMuxed() *Format {
	var best *Format
	for i := range d.Formats {
		f := &d.Formats[i]
		if f.URL == "" {
			continue
		}
		if best == nil || f.Height > best.Height {
			best = f
		}
	}
	return best
}

// --- Innertube calls ---

func innertubePost(ctx context.Context, endpoint string, body interface{}) ([]byte, error) {
	return innertubePostUA(ctx, endpoint, body, "")
}

func innertubePostUA(ctx context.Context, endpoint string, body interface{}, ua string) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	url := "https://www.youtube.com/youtubei/v1/" + endpoint + "?key=" + innertubeKey + "&prettyPrint=false"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if ua == "" {
		ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
	}
	req.Header.Set("User-Agent", ua)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("innertube %s: HTTP %d", endpoint, resp.StatusCode)
	}
	return data, nil
}

type ytClient struct {
	Name string
	Body map[string]interface{}
	UA   string
}

var searchClients = []ytClient{
	{"WEB", map[string]interface{}{"clientName": "WEB", "clientVersion": "2.20240111.09.00", "hl": "en", "gl": "US"}, ""},
	{"ANDROID", map[string]interface{}{"clientName": "ANDROID", "clientVersion": "20.10.38", "androidSdkVersion": 30, "osName": "Android", "osVersion": "11", "hl": "en", "gl": "US"}, "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip"},
	{"TVHTML5", map[string]interface{}{"clientName": "TVHTML5", "clientVersion": "7.20230405.08.01", "hl": "en", "gl": "US"}, ""},
}

var playerClients = []ytClient{
	{"ANDROID", map[string]interface{}{"clientName": "ANDROID", "clientVersion": "20.10.38", "androidSdkVersion": 30, "osName": "Android", "osVersion": "11", "hl": "en", "gl": "US"}, "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip"},
	{"ANDROID_VR", map[string]interface{}{"clientName": "ANDROID_VR", "clientVersion": "1.65.10", "deviceMake": "Oculus", "deviceModel": "Quest 3", "androidSdkVersion": 32, "osName": "Android", "osVersion": "12L", "hl": "en", "gl": "US"}, "Mozilla/5.0 (Linux; Android 12L; Quest 3)"},
	{"IOS", map[string]interface{}{"clientName": "IOS", "clientVersion": "20.10.4", "deviceMake": "Apple", "deviceModel": "iPhone16,2", "osName": "iPhone", "osVersion": "17.5.1.21F90", "hl": "en", "gl": "US"}, "com.google.ios.youtube/20.10.4 (iPhone16,2; U; CPU iOS 17_5_1 like Mac OS X)"},
	// VISIONOS: added 2026-12-02 on harness evidence — it was the only
	// candidate client (of ANDROID_TESTSUITE/IOS_19/MWEB/WEB_SAFARI/
	// WEB_CREATOR/TVHTML5_SIMPLY_EMBEDDED/VISIONOS) that returned an OK
	// playability class with formats where the WEB-family clients failed
	// (dQw4w9WgXcQ). The others won zero videos in the harness and were
	// deliberately NOT added. See tools/harness.py.
	{"VISIONOS", map[string]interface{}{"clientName": "VISIONOS", "clientVersion": "1.02", "deviceMake": "Apple", "deviceModel": "Apple Vision Pro", "osName": "visionOS", "osVersion": "1.2.24", "hl": "en", "gl": "US"}, "Mozilla/5.0 (Apple Vision Pro; visionOS 1.2) AppleWebKit/605.1.15"},
	{"WEB", map[string]interface{}{"clientName": "WEB", "clientVersion": "2.20240111.09.00", "hl": "en", "gl": "US"}, ""},
	{"TVHTML5", map[string]interface{}{"clientName": "TVHTML5", "clientVersion": "7.20230405.08.01", "hl": "en", "gl": "US"}, ""},
	{"WEB_EMBEDDED_PLAYER", map[string]interface{}{"clientName": "WEB_EMBEDDED_PLAYER", "clientVersion": "1.20240724.00.00", "hl": "en", "gl": "US"}, ""},
}

func androidContext() map[string]interface{} {
	return map[string]interface{}{
		"context": map[string]interface{}{
			"client": map[string]interface{}{
				"clientName":        "ANDROID",
				"clientVersion":     "19.09.37",
				"androidSdkVersion": 30,
				"osName":            "Android",
				"osVersion":         "11",
				"hl":                "en",
				"gl":                "US",
			},
		},
	}
}

func Search(ctx context.Context, q string) ([]Video, error) {
	var lastErr error
	for _, c := range searchClients {
		body := map[string]interface{}{"context": map[string]interface{}{"client": c.Body}, "query": q}
		data, err := innertubePostUA(ctx, "search", body, c.UA)
		if err != nil {
			lastErr = err
			continue
		}
		vids, err := ParseSearchResponse(data)
		if err != nil || len(vids) == 0 {
			if err != nil {
				lastErr = err
			} else {
				lastErr = fmt.Errorf("client %s returned 0 results", c.Name)
			}
			continue
		}
		return vids, nil
	}
	return nil, fmt.Errorf("no results from any client (upstream may be blocking): %v", lastErr)
}

// playabilityOf extracts just the playability status/reason from a raw
// player response, for logging. Never fails the request by itself.
func playabilityOf(data []byte) (status, reason string) {
	var pr struct {
		PlayabilityStatus struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"playabilityStatus"`
	}
	if err := json.Unmarshal(data, &pr); err != nil {
		return "UNPARSEABLE", err.Error()
	}
	return pr.PlayabilityStatus.Status, pr.PlayabilityStatus.Reason
}

// GetVideo resolves a video through three tiers, in order:
//  1. the Innertube client chain (fast, no exec),
//  2. yt-dlp as extraction backstop (see ytdlp.go),
//  3. a public Invidious instance API — ONLY if ACREETIONIOUS_FALLBACK_API
//     is enabled (default OFF, see fallback.go).
//
// Every client attempt is logged with its raw playability status so a
// failure is diagnosable from server logs alone.
func GetVideo(ctx context.Context, id string) (*VideoDetails, error) {
	var lastErr error
	for _, c := range playerClients {
		body := map[string]interface{}{
			"context":         map[string]interface{}{"client": c.Body},
			"videoId":         id,
			"playbackContext": map[string]interface{}{"contentPlaybackContext": map[string]interface{}{"vis": 0, "splay": false, "signatureTimestamp": 20000}},
			"racyCheckOk":     true,
			"contentCheckOk":  true,
		}
		data, err := innertubePostUA(ctx, "player", body, c.UA)
		if err != nil {
			log.Printf("player id=%s client=%s transport-error: %v", id, c.Name, err)
			lastErr = err
			continue
		}
		status, reason := playabilityOf(data)
		d, err := ParsePlayerResponse(data)
		if err != nil {
			// ALL non-OK shapes continue the chain: UNPLAYABLE, ERROR,
			// LOGIN_REQUIRED (incl. bot checks), age-gate statuses, ...
			log.Printf("player id=%s client=%s status=%s reason=%q -> continue chain", id, c.Name, status, reason)
			lastErr = err
			continue
		}
		if d.BestMuxed() == nil && len(d.Adaptive) == 0 {
			log.Printf("player id=%s client=%s status=%s but no formats with direct URLs -> continue chain", id, c.Name, status)
			lastErr = fmt.Errorf("client %s: no playable formats (ciphered or PO-token gated)", c.Name)
			continue
		}
		d.Source = "innertube:" + c.Name
		if d.BestMuxed() == nil {
			// Adaptive-only from Innertube: give yt-dlp one chance to
			// find a muxed format before settling for adaptive.
			if yd, yerr := getVideoViaYtdlp(ctx, id); yerr == nil && yd.BestMuxed() != nil {
				log.Printf("player id=%s innertube adaptive-only; yt-dlp supplied muxed (source=%s)", id, yd.Source)
				return yd, nil
			}
			log.Printf("player id=%s served adaptive-only via %s (yt-dlp muxed attempt failed or unavailable)", id, d.Source)
		} else {
			log.Printf("player id=%s served via %s status=%s muxed=%d adaptive=%d", id, d.Source, status, len(d.Formats), len(d.Adaptive))
		}
		return d, nil
	}
	log.Printf("player id=%s innertube chain exhausted: %v — trying yt-dlp backstop", id, lastErr)
	if yd, yerr := getVideoViaYtdlp(ctx, id); yerr == nil {
		log.Printf("player id=%s served via %s muxed=%d adaptive=%d", id, yd.Source, len(yd.Formats), len(yd.Adaptive))
		return yd, nil
	} else {
		log.Printf("player id=%s yt-dlp backstop failed: %v", id, yerr)
		lastErr = yerr
	}
	if fallbackEnabled() {
		if fd, ferr := getVideoViaInvidious(id); ferr == nil {
			log.Printf("player id=%s served via %s muxed=%d adaptive=%d", id, fd.Source, len(fd.Formats), len(fd.Adaptive))
			return fd, nil
		} else {
			log.Printf("player id=%s invidious fallback failed: %v", id, ferr)
			lastErr = ferr
		}
	}
	return nil, lastErr
}

func webBrowseContext() map[string]interface{} {
	return map[string]interface{}{
		"context": map[string]interface{}{
			"client": map[string]interface{}{"clientName": "WEB", "clientVersion": "2.20240111.09.00", "hl": "en", "gl": "US"},
		},
	}
}

func GetChannel(ctx context.Context, idOrHandle string) (string, []Video, error) {
	// WEB client browse (ANDROID browse returns 400). Videos-tab params.
	body := webBrowseContext()
	body["browseId"] = idOrHandle
	body["params"] = "EgZ2aWRlb3PyBgQKAjoA"
	data, err := innertubePost(ctx, "browse", body)
	if err != nil {
		return "", nil, err
	}
	// Channel name: first channelRenderer / metadata title found.
	name := idOrHandle
	var root interface{}
	if err := json.Unmarshal(data, &root); err == nil {
		walkJSON(root, func(m map[string]interface{}) {
			if md, ok := m["channelMetadataRenderer"].(map[string]interface{}); ok {
				if t, ok := md["title"].(string); ok && t != "" && name == idOrHandle {
					name = t
				}
			}
		})
	}
	vids, err := ParseSearchResponse(data)
	if err != nil {
		return name, nil, err
	}
	return name, vids, nil
}

func GetPlaylist(ctx context.Context, listID string) (string, []Video, error) {
	body := webBrowseContext()
	body["browseId"] = "VL" + listID
	data, err := innertubePost(ctx, "browse", body)
	if err != nil {
		return "", nil, err
	}
	title := "Playlist " + listID
	var root interface{}
	if err := json.Unmarshal(data, &root); err == nil {
		walkJSON(root, func(m map[string]interface{}) {
			if ph, ok := m["playlistHeaderRenderer"].(map[string]interface{}); ok {
				if t := textOf(ph["title"]); t != "" {
					title = t
				}
			}
		})
	}
	// Playlist items use playlistVideoRenderer.
	var raw interface{}
	_ = json.Unmarshal(data, &raw)
	seen := map[string]bool{}
	var out []Video
	walkJSON(raw, func(m map[string]interface{}) {
		if pv, ok := m["playlistVideoRenderer"].(map[string]interface{}); ok {
			id, _ := pv["videoId"].(string)
			if id == "" || seen[id] {
				return
			}
			seen[id] = true
			v := Video{ID: id, Type: "video", Title: textOf(pv["title"])}
			if th, ok := pv["thumbnail"].(map[string]interface{}); ok {
				if arr, ok := th["thumbnails"].([]interface{}); ok {
					v.Thumbnail = bestThumb(arr)
				}
			}
			v.Author = textOf(pv["shortBylineText"])
			if lt, ok := pv["lengthText"]; ok {
				v.LengthSeconds = parseDuration(textOf(lt))
			}
			out = append(out, v)
		}
	})
	if len(out) == 0 {
		// Fall back to generic videoRenderer walk.
		vids, _ := ParseSearchResponse(data)
		out = vids
	}
	return title, out, nil
}
