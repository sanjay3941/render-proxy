package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var chunks = sync.Pool{New: func() any { return new([32 << 10]byte) }}

type countingBody struct {
	io.ReadCloser
	counter *atomic.Uint64
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.counter.Add(uint64(n))
	return n, err
}

func validPath(p string) bool {
	if strings.ContainsAny(p, "\\%?#") || strings.Contains(p, "//") {
		return false
	}
	for _, r := range p {
		if r < 32 || r == 127 {
			return false
		}
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

var requestHeaders = []string{"Accept", "Accept-Encoding", "Accept-Language", "Content-Type", "Content-Encoding", "Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range"}
var responseHeaders = []string{"Content-Type", "Content-Encoding", "Content-Length", "Content-Range", "Content-Language", "Accept-Ranges", "Etag", "Last-Modified", "Retry-After"}

func copyHeaders(dst, src http.Header, allowed []string) {
	// Connection can nominate additional hop-by-hop headers. Never delete
	// fields already set by the relay (such as Content-Security-Policy).
	var skip map[string]bool
	for _, line := range src.Values("Connection") {
		if strings.EqualFold(line, "keep-alive") || strings.EqualFold(line, "close") {
			continue
		}
		if skip == nil {
			skip = make(map[string]bool)
		}
		for name := range strings.SplitSeq(line, ",") {
			skip[http.CanonicalHeaderKey(strings.TrimSpace(name))] = true
		}
	}
	for _, name := range allowed {
		if v := src.Values(name); len(v) > 0 && !skip[name] {
			dst[name] = v
		}
	}
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET", "HEAD", "POST", "PUT", "DELETE", "PATCH", "OPTIONS":
	default:
		w.Header().Set("Allow", "GET, HEAD, POST, PUT, DELETE, PATCH, OPTIONS")
		http.Error(w, "method not allowed", 405)
		return
	}
	alias, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/relay/"), "/")
	origin := s.cfg.Origins[alias]
	if origin == nil {
		http.Error(w, "unknown service", 404)
		return
	}
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil || !validPath(r.URL.Path) || strings.Contains(strings.ToLower(r.URL.RawPath), "%2f") ||
		len(r.Trailer) > 0 || strings.ContainsAny(r.URL.RawQuery, "#\r\n") {
		http.Error(w, "invalid path, query or trailers", 400)
		return
	}
	if r.ContentLength > s.cfg.MaxBody {
		http.Error(w, "request body too large", 413)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "relay busy", 503)
		return
	}
	start := time.Now()
	success := false
	defer func() { s.stats.finish(alias, success, time.Since(start)) }()
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	target := *origin
	target.Path = "/" + path
	target.RawQuery = r.URL.RawQuery
	out := (&http.Request{Method: r.Method, URL: &target, Header: make(http.Header), ContentLength: r.ContentLength}).WithContext(ctx)
	copyHeaders(out.Header, r.Header, requestHeaders)
	out.Header.Set("User-Agent", "Relay/1")
	if r.Body != nil && r.Body != http.NoBody {
		out.Body = countingBody{http.MaxBytesReader(w, r.Body, s.cfg.MaxBody), &s.stats.upload}
	}
	resp, err := s.transport.RoundTrip(out)
	if err != nil {
		var tooBig *http.MaxBytesError
		var ne net.Error
		switch {
		case errors.As(err, &tooBig):
			http.Error(w, "request body too large", 413)
		case errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			http.Error(w, "upstream timeout", 504)
		default:
			http.Error(w, "upstream unavailable", 502)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != 304) {
		http.Error(w, "upstream redirect or upgrade refused", 502)
		return
	}
	copyHeaders(w.Header(), resp.Header, responseHeaders)
	w.WriteHeader(resp.StatusCode)
	if r.Method != "HEAD" && resp.Body != http.NoBody {
		if err := s.stream(w, resp); err != nil {
			// Headers are committed. Signal truncation instead of appending an error body.
			panic(http.ErrAbortHandler)
		}
	}
	success = resp.StatusCode < 400
}

func (s *Server) stream(w http.ResponseWriter, resp *http.Response) error {
	chunk := chunks.Get().(*[32 << 10]byte)
	defer chunks.Put(chunk)
	controller := http.NewResponseController(w)
	live := resp.ContentLength < 0 || strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	first := true
	for {
		n, err := resp.Body.Read(chunk[:])
		if n > 0 {
			written, writeErr := w.Write(chunk[:n])
			s.stats.download.Add(uint64(written))
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
			if live || (first && int64(n) < resp.ContentLength) {
				if e := controller.Flush(); e != nil {
					return e
				}
			}
			first = false
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
