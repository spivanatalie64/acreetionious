package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Filter-bait / third-party strings that must NEVER appear in emitted
// HTML (adblocker-proof design). "youtube.com" as creator-typed text in
// a description is content, not a request; these tests use clean
// fixtures, and tools/check_same_origin.py audits live pages by
// extracting actual src/href request URLs.
var bannedInHTML = []string{
	"googlevideo", "videoplayback", "ytimg", "youtube.com", "ggpht",
	"doubleclick", "googlesyndication", "google-analytics",
}

func assertNoBait(t *testing.T, where, html string) {
	t.Helper()
	for _, b := range bannedInHTML {
		if strings.Contains(html, b) {
			t.Errorf("%s contains banned string %q", where, b)
		}
	}
}

func TestCardHTMLSameOrigin(t *testing.T) {
	v := Video{ID: "abc123XYZ09", Title: "T", Author: "A", Thumbnail: "https://i.ytimg.com/vi/abc123XYZ09/hqdefault.jpg", Type: "video"}
	h := cardHTML(v)
	if !strings.Contains(h, `src="/thumb/abc123XYZ09"`) {
		t.Errorf("card thumbnail is not same-origin /thumb: %s", h)
	}
	assertNoBait(t, "cardHTML", h)
}

func TestRenderedPageNoFilterBait(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	body := cardHTML(Video{ID: "abc123XYZ09", Title: "T", Type: "video"})
	page(rec, "Home", body, nil)
	_ = req
	assertNoBait(t, "page()", rec.Body.String())
}

func TestTokenProxyOpaque(t *testing.T) {
	tok := tokenFor("https://rr1---sn-x.googlevideo.com/videoplayback?expire=1")
	if strings.Contains(tok, "googlevideo") || strings.Contains(tok, "http") || len(tok) != 24 {
		t.Errorf("token not opaque: %q", tok)
	}
	got, ok := tokenLookup(tok)
	if !ok || !strings.Contains(got, "videoplayback") {
		t.Errorf("token lookup failed: %v %q", ok, got)
	}
	if _, ok := tokenLookup("deadbeefdeadbeefdeadbeef"); ok {
		t.Error("unknown token resolved")
	}
}

func TestClassifyYtdlpError(t *testing.T) {
	cases := map[string]VideoClass{
		"ERROR: Sign in to confirm you’re not a bot. Use --cookies": ClassBotCheck,
		"ERROR: Private video":                         ClassPrivate,
		"ERROR: This video is age-restricted":          ClassAgeGate,
		"ERROR: Join this channel to get access":       ClassPaid,
		"ERROR: Please sign in":                        ClassLogin,
		"ERROR: This video is no longer available":     ClassUnavailable,
		"ERROR: Unable to download webpage: timed out": ClassTimeout,
		"ERROR: something else entirely":               ClassUnknown,
	}
	for in, want := range cases {
		if got := classifyYtdlpError(in); got != want {
			t.Errorf("classify(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestClassifyPlayability(t *testing.T) {
	if got := classifyPlayability("LOGIN_REQUIRED", "Sign in to confirm that you're not a bot"); got != ClassBotCheck {
		t.Errorf("bot playability class = %s", got)
	}
	if got := classifyPlayability("LOGIN_REQUIRED", "Sign in to confirm your age"); got != ClassAgeGate {
		t.Errorf("age playability class = %s", got)
	}
}

func TestParseYtdlpJSON(t *testing.T) {
	data, err := os.ReadFile("testdata/ytdlp_sample.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseYtdlpJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "abc123XYZ09" || d.Title != "Sample Video" || d.Author != "Sample Channel" {
		t.Errorf("bad metadata: %+v", d.Video)
	}
	mux := d.BestMuxed()
	if mux == nil || mux.Itag != 18 {
		t.Fatalf("expected itag 18 muxed, got %+v (formats=%+v)", mux, d.Formats)
	}
	if len(d.Adaptive) != 2 {
		t.Errorf("expected 2 adaptive (137+140, storyboard skipped), got %d", len(d.Adaptive))
	}
}

func TestParseInvidiousVideo(t *testing.T) {
	js := []byte(`{"title":"T","videoId":"abc123XYZ09","description":"d","lengthSeconds":10,"viewCount":5,"author":"A","authorId":"UCx","formatStreams":[{"itag":"18","url":"/vi/abc123XYZ09/muxed.mp4","type":"video/mp4","qualityLabel":"360p"}],"adaptiveFormats":[]}`)
	d, err := parseInvidiousVideo(js, "https://example-instance.test")
	if err != nil {
		t.Fatal(err)
	}
	if d.Source != "invidious-fallback" || d.BestMuxed() == nil {
		t.Fatalf("bad fallback parse: %+v", d)
	}
	if !strings.HasPrefix(d.BestMuxed().URL, "https://example-instance.test/vi/") {
		t.Errorf("relative fallback URL not absolutized: %s", d.BestMuxed().URL)
	}
	if _, err := parseInvidiousVideo([]byte(`{"error":"Video unavailable"}`), "https://x.test"); err == nil {
		t.Error("expected error for error payload")
	}
}

func TestYtdlpExtractionCache(t *testing.T) {
	d := &VideoDetails{Source: "ytdlp:default"}
	d.ID = "cachetest01"
	ytdlpCachePut("cachetest01", d)
	got, ok := ytdlpCacheGet("cachetest01")
	if !ok || got.Source != "ytdlp:default" {
		t.Errorf("extraction cache miss: %v %+v", ok, got)
	}
}

func TestValidVideoID(t *testing.T) {
	if !validVideoID("dQw4w9WgXcQ") || validVideoID("../etc/pass") || validVideoID("short") {
		t.Error("validVideoID wrong")
	}
}
