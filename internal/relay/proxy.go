package relay

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"relay/internal/egress"
	"relay/internal/tunnel"
)

func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	// The Windows client never sends a browser Origin or uses query parameters.
	if r.URL.RawQuery != "" || r.Header.Get("Origin") != "" || r.ContentLength != 0 {
		http.Error(w, "invalid proxy request", 400)
		return
	}
	if r.Method == "HEAD" && r.Header.Get("Upgrade") == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	target := r.Header.Get(tunnel.TargetHeader)
	if r.Method != "GET" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		len(r.Header.Values(tunnel.TargetHeader)) != 1 || !egress.WebTarget(target) {
		http.Error(w, "invalid web destination", 400)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		http.Error(w, "busy", 503)
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	remote, err := s.dialWeb(ctx, target)
	cancel()
	if err != nil {
		s.stats.finish("", false, time.Since(start))
		http.Error(w, "destination unavailable", 502)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	s.stats.finish("", err == nil, time.Since(start))
	if err != nil {
		remote.Close()
		return
	}
	s.stats.tunnels.Add(1)
	defer s.stats.tunnels.Add(-1)
	client := tunnel.Wrap(s.lifetime, ws)
	tunnel.Bridge(client, remote, client, &s.stats.upload, &s.stats.download)
}
