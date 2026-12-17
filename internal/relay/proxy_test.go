package relay

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"relay/internal/tunnel"
)

func TestProxyAuthenticationAndPolicy(t *testing.T) {
	cfg := settings()
	key := strings.Repeat("a", 64)
	cfg.ProxyHash = sha256.Sum256([]byte(key))
	app := New(cfg)
	defer app.Close()
	app.dialWeb = func(context.Context, string) (net.Conn, error) {
		t.Error("unauthorized dial")
		return nil, net.ErrClosed
	}
	for _, tc := range []struct {
		path, token, addr string
		want              int
	}{
		{"/proxy", "", "example.com:443", 401}, {"/proxy", credential, "example.com:443", 401},
		{"/api/stats", key, "", 401}, {"/proxy", key, "127.0.0.1:443", 400},
		{"/proxy", key, "169.254.169.254:80", 400}, {"/proxy", key, "example.com:25", 400},
		{"/proxy", key, "[::1]:443", 400}, {"/proxy", key, "evil@host.example:443", 400},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		if tc.addr != "" {
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set(tunnel.TargetHeader, tc.addr)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("%s: got %d, want %d", tc.addr, rec.Code, tc.want)
		}
	}
}

func TestPrivateProxyEndToEnd(t *testing.T) {
	key := strings.Repeat("a", 64)
	cfg := settings()
	cfg.Origins = nil
	cfg.ProxyHash = sha256.Sum256([]byte(key))
	app := New(cfg)
	defer app.Close()
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get(tunnel.TargetHeader) != "" || r.Header.Get("Authorization") != "" {
			t.Error("proxy headers leaked")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(body)
	})
	plain := httptest.NewServer(origin)
	defer plain.Close()
	secure := httptest.NewTLSServer(origin)
	defer secure.Close()
	app.dialWeb = func(ctx context.Context, target string) (net.Conn, error) {
		var addr string
		switch target {
		case "example.com:80":
			addr = plain.Listener.Addr().String()
		case "example.com:443":
			addr = secure.Listener.Addr().String()
		default:
			t.Errorf("bad target %s", target)
			return nil, net.ErrClosed
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	front := httptest.NewTLSServer(app)
	defer front.Close()
	for _, address := range []string{"example.com:80", "example.com:443"} {
		ws, _, err := websocket.Dial(t.Context(), front.URL+"/proxy", &websocket.DialOptions{HTTPClient: front.Client(), HTTPHeader: http.Header{"Authorization": {"Bearer " + key}, tunnel.TargetHeader: {address}}})
		if err != nil {
			t.Fatal(err)
		}
		conn := tunnel.Wrap(t.Context(), ws)
		roots := x509.NewCertPool()
		roots.AddCert(secure.Certificate())
		tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil }, TLSClientConfig: &tls.Config{RootCAs: roots}}
		scheme := "http"
		if strings.HasSuffix(address, ":443") {
			scheme = "https"
		}
		req, _ := http.NewRequestWithContext(t.Context(), "POST", scheme+"://example.com/post", strings.NewReader(strings.Repeat("x", 130000)))
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		tr.CloseIdleConnections()
		if err != nil || len(b) != 130000 {
			t.Fatal(err, len(b))
		}
	}
	v := app.stats.snapshot(0)
	if !v.ProxyEnabled || v.Total != 2 || v.Successful != 2 || v.Uploaded < 260000 || v.Downloaded < 260000 {
		t.Fatalf("%+v", v)
	}
}
