package app

import (
	"net/http"
	"testing"
	"time"
)

func setProxyDisableKeepalive(t *testing.T, enabled bool) {
	t.Helper()
	old := rtCfg()
	next := old
	next.ProxyDisableKeepalive = enabled
	rtMu.Lock()
	rtVal = next
	rtMu.Unlock()
	t.Cleanup(func() {
		rtMu.Lock()
		rtVal = old
		rtMu.Unlock()
	})
}

func stdlibTransport(t *testing.T, c *http.Client) *http.Transport {
	t.Helper()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", c.Transport)
	}
	return tr
}

func TestGetStdlibClientDefaultCachedAndKeepalive(t *testing.T) {
	setProxyDisableKeepalive(t, false)

	proxyURL := "http://keepalive-cache.invalid:8080"
	c1 := getStdlibClient(proxyURL)
	c2 := getStdlibClient(proxyURL)
	if c1 != c2 {
		t.Fatal("default mode should reuse the cached *http.Client for the same proxyURL")
	}

	tr := stdlibTransport(t, c1)
	if tr.DisableKeepAlives {
		t.Fatal("default mode should keep alive connections")
	}
	if tr.MaxIdleConns != 100 {
		t.Fatalf("MaxIdleConns=%d, want 100", tr.MaxIdleConns)
	}
	if tr.MaxIdleConnsPerHost != 20 {
		t.Fatalf("MaxIdleConnsPerHost=%d, want 20", tr.MaxIdleConnsPerHost)
	}
	if tr.IdleConnTimeout != 90*time.Second {
		t.Fatalf("IdleConnTimeout=%s, want 90s", tr.IdleConnTimeout)
	}

	req, err := http.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c1.CheckRedirect(req, nil); err != http.ErrUseLastResponse {
		t.Fatalf("CheckRedirect error=%v, want http.ErrUseLastResponse", err)
	}
}

func TestGetStdlibClientFreshModeDisablesCacheAndKeepalive(t *testing.T) {
	setProxyDisableKeepalive(t, true)

	proxyURL := "http://fresh-keepalive.invalid:8080"
	c1 := getStdlibClient(proxyURL)
	c2 := getStdlibClient(proxyURL)
	if c1 == c2 {
		t.Fatal("fresh mode should return a new *http.Client for every call")
	}

	for _, c := range []*http.Client{c1, c2} {
		tr := stdlibTransport(t, c)
		if !tr.DisableKeepAlives {
			t.Fatal("fresh mode should disable keep-alives")
		}
		if tr.MaxIdleConns != 0 {
			t.Fatalf("MaxIdleConns=%d, want 0", tr.MaxIdleConns)
		}
		if tr.MaxIdleConnsPerHost != 0 {
			t.Fatalf("MaxIdleConnsPerHost=%d, want 0", tr.MaxIdleConnsPerHost)
		}
		if tr.IdleConnTimeout != 0 {
			t.Fatalf("IdleConnTimeout=%s, want 0", tr.IdleConnTimeout)
		}
		req, err := http.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.CheckRedirect(req, nil); err != http.ErrUseLastResponse {
			t.Fatalf("CheckRedirect error=%v, want http.ErrUseLastResponse", err)
		}
	}
}

func TestGetStdlibClientFreshModeBypassesCachedClient(t *testing.T) {
	setProxyDisableKeepalive(t, false)
	proxyURL := "http://fresh-bypass.invalid:8080"
	cached := getStdlibClient(proxyURL)

	setProxyDisableKeepalive(t, true)
	fresh := getStdlibClient(proxyURL)
	if fresh == cached {
		t.Fatal("fresh mode must not return a client cached under default mode")
	}
}
