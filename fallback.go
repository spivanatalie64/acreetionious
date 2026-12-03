package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// --- Tier 3 (LAST resort): public Invidious instance API fallback ---
//
// Enabled ONLY when env ACREETIONIOUS_FALLBACK_API is "1"/"true"
// (default OFF; not set in the systemd unit). Instance base URL from
// env ACREETIONIOUS_FALLBACK_INSTANCE (default https://yewtu.be).
//
// Tradeoff (also documented in README): requests for a video the first
// two tiers cannot play are sent to a third-party public instance,
// which then sees that video ID and this server's IP; that instance's
// reliability and logging policy are outside our control, and its
// proxied stream URLs expire like any other. That is why it is a
// flagged, off-by-default, third tier — never the primary path.

func fallbackEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("ACREETIONIOUS_FALLBACK_API")))
	return v == "1" || v == "true" || v == "yes"
}

func fallbackInstance() string {
	if v := strings.TrimSpace(os.Getenv("ACREETIONIOUS_FALLBACK_INSTANCE")); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	return "https://yewtu.be"
}

type invidiousAPIFormat struct {
	Itag         string `json:"itag"`
	URL          string `json:"url"`
	Type         string `json:"type"`
	QualityLabel string `json:"qualityLabel"`
	Resolution   string `json:"resolution"`
	Size         string `json:"size"`
	Bitrate      string `json:"bitrate"`
}

type invidiousAPIVideo struct {
	Title           string               `json:"title"`
	VideoID         string               `json:"videoId"`
	Description     string               `json:"description"`
	LengthSeconds   int                  `json:"lengthSeconds"`
	ViewCount       int64                `json:"viewCount"`
	Author          string               `json:"author"`
	AuthorID        string               `json:"authorId"`
	FormatStreams   []invidiousAPIFormat `json:"formatStreams"`
	AdaptiveFormats []invidiousAPIFormat `json:"adaptiveFormats"`
	Error           string               `json:"error"`
}

func (f invidiousAPIFormat) toFormat(base string) Format {
	itag, _ := strconv.Atoi(f.Itag)
	u := f.URL
	if strings.HasPrefix(u, "/") {
		u = base + u
	}
	br, _ := strconv.ParseInt(f.Bitrate, 10, 64)
	return Format{Itag: itag, URL: u, MimeType: f.Type, QualityLabel: f.QualityLabel, Quality: f.Resolution, ContentLen: f.Size, Bitrate: br}
}

// parseInvidiousVideo converts an /api/v1/videos/:id response.
func parseInvidiousVideo(data []byte, base string) (*VideoDetails, error) {
	var v invidiousAPIVideo
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	if v.Error != "" {
		return nil, fmt.Errorf("invidious fallback instance error: %s", v.Error)
	}
	if v.VideoID == "" {
		return nil, fmt.Errorf("invidious fallback: empty videoId")
	}
	d := &VideoDetails{Source: "invidious-fallback"}
	d.ID = v.VideoID
	d.Title = v.Title
	d.Author = v.Author
	d.AuthorID = v.AuthorID
	d.Description = v.Description
	d.LengthSeconds = v.LengthSeconds
	d.ViewCount = v.ViewCount
	d.Type = "video"
	d.Thumbnail = "https://i.ytimg.com/vi/" + v.VideoID + "/hqdefault.jpg"
	for _, f := range v.FormatStreams {
		d.Formats = append(d.Formats, f.toFormat(base))
	}
	for _, f := range v.AdaptiveFormats {
		d.Adaptive = append(d.Adaptive, f.toFormat(base))
	}
	return d, nil
}

func getVideoViaInvidious(id string) (*VideoDetails, error) {
	base := fallbackInstance()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	u := base + "/api/v1/videos/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Acreetionious/1.0 (+fallback)")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("invidious fallback %s: HTTP %d", base, resp.StatusCode)
	}
	return parseInvidiousVideo(data, base)
}
