package desktop

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"relay/internal/egress"
	"relay/internal/tunnel"
)

type Client struct {
	endpoint, key string
	direct        *http.Client
	httpProxy     *httputil.ReverseProxy
}

func New(server, key string) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".onrender.com") || u.Host != u.Hostname() ||
		u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(server, "?#%") || !egress.WebTarget(u.Host+":443") {
		return nil, errors.New("expected an HTTPS onrender.com service URL")
	}
	if len(key) != 64 || strings.Trim(key, "0123456789abcdef") != "" {
		return nil, errors.New("invalid device key")
	}
	c := &Client{endpoint: "https://" + u.Host + "/proxy", key: key}
	// Always open a direct TLS connection to Render to avoid system proxy recursion.
	c.direct = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 12 * time.Second, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	tr := &http.Transport{DisableCompression: true, IdleConnTimeout: 45 * time.Second, MaxIdleConns: 32,
		ResponseHeaderTimeout: 60 * time.Second, MaxResponseHeaderBytes: 128 << 10,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, _ := net.SplitHostPort(address)
			if port != "80" {
				return nil, errors.New("only HTTP on port 80")
			}
			return c.open(ctx, address)
		}}
	c.httpProxy = &httputil.ReverseProxy{Transport: tr, ErrorLog: log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.Host = p.Out.URL.Host
			p.Out.Header.Del("Proxy-Authorization")
			p.Out.Header.Del(tunnel.TargetHeader)
		}}
	return c, nil
}

func (c *Client) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "HEAD", c.endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	res, err := c.direct.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 204 {
		return fmt.Errorf("device authentication check returned HTTP %d", res.StatusCode)
	}
	return nil
}

func (c *Client) open(ctx context.Context, target string) (net.Conn, error) {
	if !egress.WebTarget(target) {
		return nil, errors.New("invalid web target")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, c.endpoint, &websocket.DialOptions{HTTPClient: c.direct,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.key}, tunnel.TargetHeader: {target}}})
	if err != nil {
		return nil, err
	}
	// The handshake context ends here. The accepted socket has its own lifetime.
	return tunnel.Wrap(context.Background(), ws), nil
}

func (c *Client) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "CONNECT" {
		if r.URL.Scheme != "http" || r.URL.Host == "" || r.URL.User != nil || r.URL.Opaque != "" || (r.URL.Port() != "" && r.URL.Port() != "80") ||
			r.Method == "TRACE" || r.Header.Get("Upgrade") != "" || !egress.WebTarget(net.JoinHostPort(r.URL.Hostname(), "80")) {
			http.Error(w, "expected a public HTTP proxy request", 400)
			return
		}
		c.httpProxy.ServeHTTP(w, r)
		return
	}
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" || r.ContentLength != 0 || r.RequestURI != r.Host || !egress.WebTarget(r.Host) {
		http.Error(w, "expected a public HTTPS host on port 443", 400)
		return
	}
	remote, err := c.open(r.Context(), r.Host)
	if err != nil {
		http.Error(w, "Render connection failed", 502)
		return
	}
	local, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		remote.Close()
		return
	}
	if _, err = io.WriteString(local, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		local.Close()
		remote.Close()
		return
	}
	// Preserve any TLS handshake bytes that arrived with CONNECT.
	tunnel.Bridge(local, remote, buf.Reader, nil, nil)
}
