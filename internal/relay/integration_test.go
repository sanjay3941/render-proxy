package relay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/config"
)

const credential = "test-only-token-0123456789abcdef"

func settings() config.Config {
	origin, _ := url.Parse("http://api.example.org")
	return config.Config{Origins: map[string]*url.URL{"api": origin}, TokenHash: sha256.Sum256([]byte(credential)),
		Rate: 1000000, Burst: 1000000, Concurrency: 128, Timeout: 5 * time.Second, MaxBody: 8 << 20, ProbeInterval: 30 * time.Second, ProbePath: "/health"}
}

type fixture struct {
	*Server
	url    string
	client *http.Client
	dials  atomic.Int32
}

func setup(t testing.TB, c config.Config, handler http.HandlerFunc) *fixture {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	f := &fixture{Server: New(c)}
	t.Cleanup(f.Close)
	// Only tests can replace the production dialer with a loopback fixture.
	f.transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "api.example.org:80" {
			t.Errorf("unexpected address %s", addr)
			return nil, net.ErrClosed
		}
		f.dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	front := httptest.NewUnstartedServer(f.Server)
	front.Config.ConnState = f.ConnState
	front.Start()
	t.Cleanup(front.Close)
	f.url = front.URL
	f.client = front.Client()
	f.client.Timeout = 10 * time.Second
	f.client.Transport.(*http.Transport).MaxIdleConnsPerHost = 512
	return f
}

func (f *fixture) call(method, path string, body io.Reader) (*http.Response, error) {
	r, err := http.NewRequest(method, f.url+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+credential)
	return f.client.Do(r)
}

func (f *fixture) get(t testing.TB, path string, status int) string {
	t.Helper()
	res, err := f.call("GET", path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		t.Fatalf("%s: %d %q %v", path, res.StatusCode, b, err)
	}
	return string(b)
}

func TestForwardAndMetrics(t *testing.T) {
	f := setup(t, settings(), func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.example.org" || r.URL.RequestURI() != "/v1/a%20b?q=a%2Bb" || r.Method != "POST" {
			t.Errorf("unexpected target %s %s %s", r.Host, r.Method, r.URL)
		}
		for _, key := range []string{"Authorization", "Cookie", "X-Forwarded-For", "Forwarded", "X-Api-Key", "X-Original-URL", "Proxy-Authorization"} {
			if r.Header.Get(key) != "" {
				t.Errorf("leaked %s", key)
			}
		}
		if r.Header.Get("Content-Type") != "text/plain" {
			t.Error("missing content type")
		}
		w.Header().Set("Set-Cookie", "sid=bad")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "text/plain")
		io.Copy(w, r.Body)
	})
	for i := 0; i < 3; i++ {
		r, _ := http.NewRequest("POST", f.url+"/relay/api/v1/a%20b?q=a%2Bb", strings.NewReader("hello"))
		r.Host = "attacker.example"
		r.Header.Set("Authorization", "Bearer "+credential)
		r.Header.Set("Content-Type", "text/plain")
		for _, key := range []string{"Cookie", "X-Forwarded-For", "Forwarded", "X-Api-Key", "X-Original-URL", "Proxy-Authorization"} {
			r.Header.Set(key, "untrusted")
		}
		res, err := f.client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(b) != "hello" || res.StatusCode != 200 || res.Header.Get("Set-Cookie") != "" || res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(string(b), err, res.Header)
		}
	}
	if f.dials.Load() != 1 {
		t.Error("connection not reused")
	}
	f.stats.sample()
	raw := f.get(t, "/api/stats", 200)
	var v snapshot
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	if v.Total != 3 || v.Successful != 3 || v.Uploaded != 15 || v.Downloaded != 15 || v.Average <= 0 || v.Connections < 1 || v.ActiveConnections < 1 || v.Memory == 0 || v.History[0].Down <= 0 {
		t.Fatalf("%+v", v)
	}
	if strings.Contains(raw, credential) || strings.Contains(raw, "example.org") {
		t.Fatal("sensitive stats")
	}
}

func TestEndpointsAndValidation(t *testing.T) {
	f := setup(t, settings(), func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected upstream call") })
	for _, tc := range []struct {
		method, path, token string
		status              int
	}{
		{"GET", "/healthz", "", 200}, {"GET", "/", "", 200}, {"GET", "/app.js", "", 200}, {"GET", "/style.css", "", 200},
		{"POST", "/healthz", "", 405}, {"GET", "/api/stats", "", 401}, {"GET", "/relay/api/", "bad", 401},
		{"GET", "/relay/other/", credential, 404}, {"GET", "/relay/api//evil", credential, 400},
		{"GET", "/relay/api/a%2Fb", credential, 400}, {"GET", "/relay/api/%2e%2e/admin", credential, 400},
		{"GET", "/relay/api/%252e%252e", credential, 400}, {"GET", "/relay/api/%5Ctest", credential, 400},
		{"GET", "/relay/api/?a=%zz", credential, 400}, {"TRACE", "/relay/api/", credential, 405},
		{"GET", "http://127.0.0.1/relay/api/", credential, 400}, {"CONNECT", "example.com:443", credential, 400},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s: %d", tc.path, w.Code)
		}
	}
	if f.dials.Load() != 0 {
		t.Fatal("unexpected dial")
	}
}

func TestStreamingAndConcurrencyLimit(t *testing.T) {
	c := settings()
	c.Concurrency = 1
	release := make(chan struct{})
	f := setup(t, c, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "a")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, "b")
	})
	res, err := f.call("GET", "/relay/api/", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b := make([]byte, 1)
	if _, err = io.ReadFull(res.Body, b); err != nil || string(b) != "a" {
		t.Fatal(err)
	}
	if len(f.slots) != 1 {
		t.Fatal("not streaming")
	}
	f.get(t, "/relay/api/", 503)
	close(release)
	rest, err := io.ReadAll(res.Body)
	if err != nil || string(rest) != "b" {
		t.Fatal(err, string(rest))
	}
}

func TestTimeoutRedirectAndProbe(t *testing.T) {
	c := settings()
	c.Timeout = 250 * time.Millisecond
	f := setup(t, c, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			if r.Method != "HEAD" || r.Header.Get("Authorization") != "" {
				t.Error("invalid probe")
			}
			w.WriteHeader(204)
		case "/slow":
			<-r.Context().Done()
		case "/redirect":
			http.Redirect(w, r, "http://127.0.0.1/", 302)
		case "/error":
			w.WriteHeader(503)
		default:
			t.Error("unexpected request")
		}
	})
	f.probe(t.Context(), "api")
	f.get(t, "/relay/api/redirect", 502)
	f.get(t, "/relay/api/slow", 504)
	f.get(t, "/relay/api/error", 503)
	v := f.stats.snapshot(0)
	if v.Total != 3 || v.Failed != 3 || v.Services[0].Status != "online" || v.Services[0].Code != 204 {
		t.Fatalf("%+v", v)
	}
}

func TestRateAndSizeLimits(t *testing.T) {
	c := settings()
	c.MaxBody = 4
	c.Rate, c.Burst = 1, 2
	f := setup(t, c, func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) })
	for _, body := range []io.Reader{strings.NewReader("excess"), io.NopCloser(strings.NewReader("excess"))} {
		res, err := f.call("POST", "/relay/api/", body)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 413 {
			t.Errorf("got %d", res.StatusCode)
		}
	}
	f.get(t, "/relay/api/", 429)
	f.get(t, "/api/stats", 200)
}

func TestConcurrentRequests(t *testing.T) {
	f := setup(t, settings(), func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	var wg sync.WaitGroup
	for range 48 {
		wg.Go(func() {
			res, err := f.call("GET", "/relay/api/", nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			if _, err := io.Copy(io.Discard, res.Body); err != nil || res.StatusCode != 200 {
				t.Error(err, res.StatusCode)
			}
			f.stats.snapshot(len(f.slots))
		})
	}
	wg.Wait()
	if f.stats.snapshot(0).Successful != 48 {
		t.Fatal("incorrect total")
	}
}
