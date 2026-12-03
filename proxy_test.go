package main

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestProxiedTransport(t *testing.T) {
	tr, err := proxiedTransport("socks5://10.99.0.2:1080")
	if err != nil {
		t.Fatalf("proxiedTransport: %v", err)
	}
	if tr.Proxy == nil {
		t.Fatal("transport has no Proxy func")
	}
	u, err := tr.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "www.youtube.com"}})
	if err != nil {
		t.Fatalf("Proxy(): %v", err)
	}
	if u == nil || u.Scheme != "socks5" || u.Host != "10.99.0.2:1080" {
		t.Fatalf("Proxy() = %v, want socks5://10.99.0.2:1080", u)
	}
	if _, err := proxiedTransport("://bad"); err == nil {
		t.Fatal("expected error for invalid proxy URL")
	}
}

// The yt-dlp argv only gains --proxy when ACREETIONIOUS_PROXY is set in
// the environment of the test process (upstreamProxy caches via Once),
// so this test is conditional: CI runs it both ways.
func TestYtdlpArgsProxy(t *testing.T) {
	args := ytdlpArgs(potConfig{}, ytdlpAttempt{Name: "default"}, "dQw4w9WgXcQ")
	joined := strings.Join(args, " ")
	if want := os.Getenv("ACREETIONIOUS_PROXY"); want != "" {
		if !strings.Contains(joined, "--proxy "+want) {
			t.Fatalf("args %q missing --proxy %s", joined, want)
		}
	} else if strings.Contains(joined, "--proxy") {
		t.Fatalf("args %q unexpectedly contain --proxy with env unset", joined)
	}
}
