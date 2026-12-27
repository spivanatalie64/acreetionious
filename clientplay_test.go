package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testFallbackID = "AOaLcLb3pEw"

func TestClientLinksHTML(t *testing.T) {
	h := clientLinksHTML(testFallbackID)
	for _, want := range []string{
		`mpv://watch?v=` + testFallbackID,
		`href="/out?v=` + testFallbackID + `"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("clientLinksHTML missing %q: %s", want, h)
		}
	}
	// Same-origin by construction: no third-party URL in emitted HTML.
	if strings.Contains(h, "youtube.com") || strings.Contains(h, "youtube-nocookie.com") || strings.Contains(h, "<iframe") {
		t.Errorf("links-only HTML must not contain third-party URLs or the embed: %s", h)
	}
}

func TestClientFallbackHTML(t *testing.T) {
	h := clientFallbackHTML(testFallbackID)
	for _, want := range []string{
		`mpv://watch?v=` + testFallbackID,
		`href="/out?v=` + testFallbackID + `"`,
		`youtube-nocookie.com/embed/`,
		`id="ytembed-btn"`,
		`var id="` + testFallbackID + `"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("clientFallbackHTML missing %q", want)
		}
	}
	// The iframe must be created only by the click handler: the initial
	// HTML must not already request anything from YouTube.
	if strings.Contains(h, "<iframe") {
		t.Error("embed iframe must not be pre-rendered in the HTML")
	}
	// Banned-string invariant: emitted attrs must not carry youtube.com.
	if strings.Contains(h, "youtube.com") {
		t.Error("fallback HTML contains youtube.com outside the click-time script")
	}
}

func TestHandleOutRedirect(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/out?v="+testFallbackID, nil)
	handleOut(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "https://www.youtube.com/watch?v="+testFallbackID {
		t.Errorf("Location = %q", loc)
	}
	bad := httptest.NewRecorder()
	handleOut(bad, httptest.NewRequest(http.MethodGet, "/out?v=../etc/pass", nil))
	if bad.Code != http.StatusNotFound {
		t.Errorf("invalid id status = %d, want 404", bad.Code)
	}
}

func TestClientPlaybackInvalidID(t *testing.T) {
	for _, bad := range []string{"", "short", "../etc/pass", "dQw4w9WgXcQ\"onmouseover=x", "dQw4w9WgXcQ&x"} {
		if got := clientLinksHTML(bad); got != "" {
			t.Errorf("clientLinksHTML(%q) = %q, want empty", bad, got)
		}
		if got := clientFallbackHTML(bad); got != "" {
			t.Errorf("clientFallbackHTML(%q) = %q, want empty", bad, got)
		}
	}
}

func TestParseOEmbed(t *testing.T) {
	title, author := parseOEmbed([]byte(`{"title":"Hi Sam Altman, I’m Back","author_name":"Linus Tech Tips"}`))
	if title != "Hi Sam Altman, I’m Back" || author != "Linus Tech Tips" {
		t.Errorf("parseOEmbed = %q / %q", title, author)
	}
	if title, author := parseOEmbed([]byte("not json")); title != "" || author != "" {
		t.Errorf("parseOEmbed garbage = %q / %q", title, author)
	}
}

func TestFetchOEmbed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" {
			http.Error(w, "missing format", http.StatusBadRequest)
			return
		}
		if got := r.URL.Query().Get("url"); got != "https://www.youtube.com/watch?v="+testFallbackID {
			http.Error(w, "bad url param: "+got, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"title":"T","author_name":"A"}`))
	}))
	defer srv.Close()
	old := oembedEndpoint
	oembedEndpoint = srv.URL
	defer func() { oembedEndpoint = old }()

	title, author := fetchOEmbed(context.Background(), testFallbackID)
	if title != "T" || author != "A" {
		t.Errorf("fetchOEmbed = %q / %q, want T / A", title, author)
	}
	if title, author := fetchOEmbed(context.Background(), "bad"); title != "" || author != "" {
		t.Errorf("fetchOEmbed(invalid id) = %q / %q, want empty", title, author)
	}
}

func TestRenderWatchFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"title":"Hi Sam Altman, I’m Back","author_name":"Linus Tech Tips"}`))
	}))
	defer srv.Close()
	old := oembedEndpoint
	oembedEndpoint = srv.URL
	defer func() { oembedEndpoint = old }()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/watch?v="+testFallbackID, nil)
	renderWatchFallback(rec, req, testFallbackID, "login-required (YouTube bot check): ERROR: sign in to confirm you’re not a bot")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<title>Hi Sam Altman, I’m Back - Acreetionious</title>`,
		`<h1>Hi Sam Altman, I’m Back</h1>`,
		`Linus Tech Tips`,
		`src="/thumb/` + testFallbackID + `"`,
		`mpv://watch?v=` + testFallbackID,
		`href="/out?v=` + testFallbackID + `"`,
		`youtube-nocookie.com/embed/`,
		`login-required (YouTube bot check)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fallback body missing %q", want)
		}
	}

	// Invalid ID stays a plain error page with no scheme links.
	rec2 := httptest.NewRecorder()
	renderWatchFallback(rec2, req, "../etc/pass", "bad id")
	body2 := rec2.Body.String()
	if rec2.Code != http.StatusOK {
		t.Fatalf("invalid id status = %d", rec2.Code)
	}
	for _, forbidden := range []string{"mpv://", "youtube-nocookie.com", "/out?v="} {
		if strings.Contains(body2, forbidden) {
			t.Errorf("invalid id page contains %q", forbidden)
		}
	}
}
