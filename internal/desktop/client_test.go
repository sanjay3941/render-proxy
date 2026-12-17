package desktop

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"relay/internal/config"
	"relay/internal/relay"
	"relay/internal/tunnel"
)

func TestLocalProxy(t *testing.T) {
	key := strings.Repeat("a", 64)
	for _, bad := range []string{"http://test.onrender.com", "https://test.onrender.com.evil.org", "https://test.onrender.com/path", "https://a@b.onrender.com"} {
		if _, err := New(bad, key); err == nil {
			t.Error(bad)
		}
	}
	app := relay.New(config.Config{ProxyHash: sha256.Sum256([]byte(key)), Rate: 10, Burst: 10, Concurrency: 10, Timeout: time.Second})
	defer app.Close()
	front := httptest.NewTLSServer(app)
	defer front.Close()
	c, err := New("https://test.onrender.com", key)
	if err != nil {
		t.Fatal(err)
	}
	c.direct = front.Client()
	c.endpoint = front.URL + "/proxy"
	if err := c.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"localhost:443", "example.com:8080", "[::1]:443", "169.254.169.254:443"} {
		req := httptest.NewRequest("CONNECT", addr, nil)
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	req := httptest.NewRequest("GET", "/untrusted-page", nil)
	w := httptest.NewRecorder()
	c.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func TestBrowserProxy(t *testing.T) {
	key := strings.Repeat("a", 64)
	target := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Authorization") != "" {
			t.Error("leaked proxy headers")
		}
		io.WriteString(w, "through relay")
	})
	secure := httptest.NewTLSServer(target)
	defer secure.Close()
	plain := httptest.NewServer(target)
	defer plain.Close()
	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("device key absent")
			w.WriteHeader(401)
			return
		}
		addr := secure.Listener.Addr().String()
		switch r.Header.Get(tunnel.TargetHeader) {
		case "example.com:80":
			addr = plain.Listener.Addr().String()
		case "example.com:443":
		default:
			t.Error("unknown destination")
			w.WriteHeader(400)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peer, err := net.Dial("tcp", addr)
		if err != nil {
			ws.CloseNow()
			t.Error(err)
			return
		}
		stream := tunnel.Wrap(t.Context(), ws)
		tunnel.Bridge(stream, peer, stream, nil, nil)
	}))
	defer front.Close()
	c, err := New("https://test.onrender.com", key)
	if err != nil {
		t.Fatal(err)
	}
	c.endpoint = front.URL + "/proxy"
	c.direct = front.Client()
	defer c.httpProxy.Transport.(*http.Transport).CloseIdleConnections()
	local := httptest.NewServer(c)
	defer local.Close()
	addr, _ := url.Parse(local.URL)
	roots := x509.NewCertPool()
	roots.AddCert(secure.Certificate())
	browser := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(addr), TLSClientConfig: &tls.Config{RootCAs: roots}}, Timeout: 5 * time.Second}
	defer browser.CloseIdleConnections()
	for _, scheme := range []string{"http", "https"} {
		res, err := browser.Get(scheme + "://example.com/")
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(b) != "through relay" {
			t.Fatalf("%s %q %v", scheme, b, err)
		}
	}
}
