package relay

import (
	"context"
	"net"
	"net/http"
	runtimemetrics "runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"relay/internal/config"
)

type service struct {
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Code     int     `json:"code"`
	Checked  int64   `json:"checked"`
	Latency  float64 `json:"latencyMs"`
	Requests uint64  `json:"requests"`
}

type point struct {
	Time int64   `json:"time"`
	Up   float64 `json:"up"`
	Down float64 `json:"down"`
}

type snapshot struct {
	ProxyEnabled      bool      `json:"proxyEnabled"`
	ActiveTunnels     int64     `json:"activeTunnels"`
	Uptime            int64     `json:"uptime"`
	Active            int       `json:"active"`
	Connections       int64     `json:"connections"`
	ActiveConnections int       `json:"activeConnections"`
	Total             uint64    `json:"total"`
	Successful        uint64    `json:"successful"`
	Failed            uint64    `json:"failed"`
	Average           float64   `json:"averageMs"`
	Uploaded          uint64    `json:"uploaded"`
	Downloaded        uint64    `json:"downloaded"`
	CPU               float64   `json:"cpu"`
	Memory            uint64    `json:"memory"`
	Services          []service `json:"services"`
	History           []point   `json:"history"`
}

type metrics struct {
	proxyEnabled     bool
	tunnels          atomic.Int64
	connections      int64
	busy             map[net.Conn]struct{}
	upload, download atomic.Uint64
	mu               sync.Mutex
	start, last      time.Time
	up, down         uint64
	cpuTime          time.Duration
	cpu              float64
	history          []point
	success, failed  uint64
	elapsed          float64
	services         map[string]*service
}

func (m *metrics) init(c config.Config) {
	m.proxyEnabled = c.ProxyHash != [32]byte{}
	m.start = time.Now()
	m.busy = make(map[net.Conn]struct{})
	m.last = m.start
	m.cpuTime = processCPU()
	m.services = make(map[string]*service)
	for name := range c.Origins {
		m.services[name] = &service{Name: name, Status: "pending"}
	}
	m.history = make([]point, 0, 30)
}

func (m *metrics) finish(name string, success bool, t time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if success {
		m.success++
	} else {
		m.failed++
	}
	m.elapsed += float64(t) / float64(time.Millisecond)
	if name != "" {
		m.services[name].Requests++
	}
}

func (m *metrics) sample() {
	now := time.Now()
	used := processCPU()
	up, down := m.upload.Load(), m.download.Load()
	m.mu.Lock()
	defer m.mu.Unlock()
	delta := now.Sub(m.last)
	if delta <= 0 {
		return
	}
	m.cpu = max(0, 100*float64(used-m.cpuTime)/float64(delta))
	if len(m.history) == cap(m.history) {
		m.history = m.history[:copy(m.history, m.history[1:])]
	}
	m.history = append(m.history, point{now.UnixMilli(), float64(up-m.up) / delta.Seconds(), float64(down-m.down) / delta.Seconds()})
	m.last, m.cpuTime, m.up, m.down = now, used, up, down
}

func (m *metrics) snapshot(active int) snapshot {
	mem := []runtimemetrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	runtimemetrics.Read(mem)
	v := snapshot{Uptime: int64(time.Since(m.start).Seconds()), Active: active,
		Services: make([]service, 0, len(m.services)), ProxyEnabled: m.proxyEnabled, ActiveTunnels: m.tunnels.Load(),
		Memory: mem[0].Value.Uint64() - mem[1].Value.Uint64(), Uploaded: m.upload.Load(), Downloaded: m.download.Load()}
	m.mu.Lock()
	v.Successful, v.Failed, v.Total = m.success, m.failed, m.success+m.failed
	v.Connections, v.ActiveConnections = m.connections+v.ActiveTunnels, len(m.busy)+int(v.ActiveTunnels)
	v.Average = m.elapsed / float64(max(1, v.Total))
	v.CPU = m.cpu
	v.History = slices.Clone(m.history)
	for _, svc := range m.services {
		v.Services = append(v.Services, *svc)
	}
	m.mu.Unlock()
	slices.SortFunc(v.Services, func(a, b service) int { return strings.Compare(a.Name, b.Name) })
	return v
}

func (s *Server) probe(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, min(s.cfg.Timeout, 4*time.Second))
	defer cancel()
	target := *s.cfg.Origins[name]
	target.Path = s.cfg.ProbePath
	req := (&http.Request{Method: "HEAD", URL: &target, Header: http.Header{"User-Agent": {"Relay-Probe/1"}}}).WithContext(ctx)
	start := time.Now()
	res, err := s.transport.RoundTrip(req)
	code, status := 0, "offline"
	if err == nil {
		code = res.StatusCode
		res.Body.Close()
		if code >= 200 && code < 300 {
			status = "online"
		}
	}
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	svc := s.stats.services[name]
	svc.Checked = time.Now().Unix()
	svc.Latency = float64(time.Since(start)) / float64(time.Millisecond)
	svc.Code, svc.Status = code, status
}
