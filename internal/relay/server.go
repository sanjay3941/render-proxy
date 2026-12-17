package relay

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"relay/internal/config"
	"relay/internal/egress"
)

//go:embed web/*
var web embed.FS

type bucket struct {
	mu                  sync.Mutex
	tokens, rate, burst float64
	last                time.Time
}

func newBucket(rate, burst int) *bucket {
	return &bucket{tokens: float64(burst), rate: float64(rate), burst: float64(burst), last: time.Now()}
}

func (b *bucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type Server struct {
	dialWeb                func(context.Context, string) (net.Conn, error)
	lifetime               context.Context
	stop                   context.CancelFunc
	cfg                    config.Config
	transport              *http.Transport
	calls, failures, polls *bucket
	slots                  chan struct{}
	stats                  metrics
}

func New(c config.Config) *Server {
	dialer := egress.New(c.Origins)
	s := &Server{cfg: c, calls: newBucket(c.Rate, c.Burst), failures: newBucket(5, 20), polls: newBucket(10, 20),
		slots: make(chan struct{}, c.Concurrency),
		transport: &http.Transport{
			DialContext:       dialer.DialContext, // no environment proxy
			ForceAttemptHTTP2: true, DisableCompression: true,
			MaxIdleConns: c.Concurrency, MaxIdleConnsPerHost: min(c.Concurrency, 64),
			MaxConnsPerHost: c.Concurrency + 1, IdleConnTimeout: 90 * time.Second,
			TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: c.Timeout,
			MaxResponseHeaderBytes: 64 << 10,
		}}
	s.lifetime, s.stop = context.WithCancel(context.Background())
	s.dialWeb = dialer.DialWeb
	s.stats.init(c)
	return s
}

func (s *Server) Close() { s.stop(); s.transport.CloseIdleConnections() }

func (s *Server) ConnState(conn net.Conn, state http.ConnState) {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	switch state {
	case http.StateNew:
		s.stats.connections++
	case http.StateActive:
		s.stats.busy[conn] = struct{}{}
	case http.StateIdle:
		delete(s.stats.busy, conn)
	case http.StateClosed, http.StateHijacked:
		delete(s.stats.busy, conn)
		s.stats.connections--
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	proxy := r.URL.Path == "/proxy" && s.cfg.ProxyHash != [32]byte{}
	if r.URL.IsAbs() || r.URL.Host != "" || r.URL.Opaque != "" || r.Method == "CONNECT" || strings.HasPrefix(r.URL.Path, "//") ||
		(!proxy && r.Header.Get("Upgrade") != "") || len(r.RequestURI) > 8192 {
		http.Error(w, "invalid request", 400)
		return
	}
	path := r.URL.Path
	if path == "/healthz" || path == "/" || path == "/app.js" || path == "/style.css" {
		if !readOnly(w, r) {
			return
		}
		if path == "/healthz" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte("ok\n"))
			return
		}
		if path == "/" {
			path = "/index.html"
		}
		h.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		http.ServeFileFS(w, r, web, "web"+path)
		return
	}
	auth := r.Header.Values("Authorization")
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	digest := sha256.Sum256([]byte(token))
	expected := s.cfg.TokenHash
	if proxy {
		expected = s.cfg.ProxyHash
	}
	if len(auth) != 1 || !strings.EqualFold(scheme, "Bearer") || len(token) < 32 || subtle.ConstantTimeCompare(digest[:], expected[:]) != 1 {
		if !s.failures.allow() {
			limited(w)
			return
		}
		h.Set("WWW-Authenticate", "Bearer")
		http.Error(w, "authentication required", 401)
		return
	}
	if path == "/api/stats" {
		if !readOnly(w, r) {
			return
		}
		if !s.polls.allow() {
			limited(w)
			return
		}
		h.Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.stats.snapshot(len(s.slots)))
		return
	}
	if !proxy && !strings.HasPrefix(path, "/relay/") {
		http.NotFound(w, r)
		return
	}
	if !s.calls.allow() {
		limited(w)
		return
	}
	if proxy {
		s.proxy(w, r)
		return
	}
	s.forward(w, r)
}

func readOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", 405)
	return false
}

func limited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	http.Error(w, "rate limit exceeded", 429)
}

func (s *Server) Monitor(ctx context.Context) {
	samples := time.NewTicker(2 * time.Second)
	probes := time.NewTicker(s.cfg.ProbeInterval)
	defer samples.Stop()
	defer probes.Stop()
	var pending sync.WaitGroup
	defer pending.Wait()
	check := func() {
		for name := range s.cfg.Origins {
			pending.Go(func() { s.probe(ctx, name) })
		}
	}
	check()
	for {
		select {
		case <-ctx.Done():
			return
		case <-samples.C:
			s.stats.sample()
		case <-probes.C:
			check()
		}
	}
}
