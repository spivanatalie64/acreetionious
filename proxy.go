package main

import (
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
)

// Upstream proxy support (ACREETIONIOUS_PROXY).
//
// When ACREETIONIOUS_PROXY is set (e.g. socks5://10.99.0.2:1080), ALL
// upstream traffic from this process is routed through that proxy:
// the Innertube/API client, the video downloader, thumbnails and the
// fallback API (they all share httpClient / downloadHTTPClient, whose
// transports are replaced below). The yt-dlp tier gets the same proxy
// via an explicit --proxy argument (see ytdlp.go).
//
// This exists so the service can egress through a VPN that lives in a
// separate network namespace (only a SOCKS endpoint on a veth pair is
// exposed to this process) while the host's default route is untouched.
// Fail-closed by construction: if the proxy is unreachable, requests
// fail — the transports below never fall back to a direct connection,
// because the proxy is configured on the transport itself, not via the
// environment (no ProxyFromEnvironment anywhere in this process).

var (
	proxyOnce sync.Once
	proxyVal  string
)

// upstreamProxy returns the trimmed ACREETIONIOUS_PROXY value ("" = off).
func upstreamProxy() string {
	proxyOnce.Do(func() {
		proxyVal = os.Getenv("ACREETIONIOUS_PROXY")
	})
	return proxyVal
}

// proxiedTransport builds a transport that sends everything through
// the configured proxy. It clones http.DefaultTransport so connection
// pooling / HTTP2 behaviour matches the standard library defaults.
func proxiedTransport(raw string) (*http.Transport, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(u)
	return tr, nil
}

// init routes the shared clients through the proxy when configured.
// Runs before main(); youtube.go's clients are package-level too, and
// Go initializes files' vars before init() bodies in dependency order —
// to be safe this only touches the clients' Transport fields, which is
// valid regardless of when it runs (the clients are already allocated
// by their package-level initializers in this same package).
func init() {
	raw := upstreamProxy()
	if raw == "" {
		return
	}
	tr, err := proxiedTransport(raw)
	if err != nil {
		// Fail loudly and stay direct rather than crash-looping the
		// service on a typo'd env value; the operator sees it in the
		// journal at every boot.
		log.Printf("ACREETIONIOUS_PROXY: invalid proxy URL %q: %v — upstream proxy DISABLED", raw, err)
		return
	}
	httpClient.Transport = tr
	downloadHTTPClient.Transport = tr
	// Log the endpoint without any userinfo (there is none in our
	// deployment, but never print credentials to a journal).
	u, _ := url.Parse(raw)
	log.Printf("upstream proxy ENABLED for all Innertube/download traffic: %s://%s", u.Scheme, u.Host)
}
