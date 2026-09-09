package tools

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func parseFetchURLForTest(raw string) (*url.URL, error) { return url.Parse(raw) }

func TestFetchIPAllowed_BlocksInternalRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "::1",
		"10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "169.254.1.1",
		"0.0.0.0", "::",
		"100.64.0.1", "100.127.255.254",
		"224.0.0.1", "ff02::1",
		"fd00::1",
		"::ffff:127.0.0.1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("bad test address %q", s)
		}
		if fetchIPAllowed(ip) {
			t.Errorf("%s should not be fetchable", s)
		}
	}

	allowed := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:4700::1", "100.63.255.255", "100.128.0.1"}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("bad test address %q", s)
		}
		if !fetchIPAllowed(ip) {
			t.Errorf("%s should be fetchable", s)
		}
	}
}

// The transport must refuse a loopback connection even when the URL check is
// bypassed, which is what protects against a host that resolves to a public
// address at validation time and a private one at dial time.
func TestWebFetchTransport_RefusesLoopbackDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("should never be read"))
	}))
	defer srv.Close()

	client := &http.Client{Transport: webFetchTransport()}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("transport connected to a loopback test server")
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateFetchURL_Rejects(t *testing.T) {
	for _, raw := range []string{
		"file:///etc/passwd",
		"http://localhost:8080/",
		"http://127.0.0.1/",
		"http://user:pass@example.com/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/",
		"http://0.0.0.0/",
	} {
		u, err := parseFetchURLForTest(raw)
		if err != nil {
			continue // unparseable is a rejection too
		}
		if err := ValidateFetchURL(u); err == nil {
			t.Errorf("%s should be rejected", raw)
		}
	}
}
