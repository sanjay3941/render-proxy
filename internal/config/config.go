package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"relay/internal/egress"
)

type Config struct {
	Port, Rate, Burst, Concurrency int
	MaxBody                        int64
	Timeout, ProbeInterval         time.Duration
	ProbePath                      string
	Origins                        map[string]*url.URL
	TokenHash                      [32]byte
	ProxyHash                      [32]byte
}

var alias = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
var tokenFormat = regexp.MustCompile("^[A-Za-z0-9_~.+/=-]{32,256}$")
var probeFormat = regexp.MustCompile("^/[a-zA-Z0-9._/-]*$")

func Load() (Config, error) {
	var c Config
	token := os.Getenv("RELAY_TOKEN")
	if !tokenFormat.MatchString(token) {
		return c, errors.New("RELAY_TOKEN must contain 32-256 token characters")
	}
	c.TokenHash = sha256.Sum256([]byte(token))
	if key, ok := os.LookupEnv("PROXY_KEY_SHA256"); ok {
		decoded, err := hex.DecodeString(key)
		if err == nil && len(decoded) == 32 {
			copy(c.ProxyHash[:], decoded)
		}
		if c.ProxyHash == [32]byte{} || c.ProxyHash == c.TokenHash || c.ProxyHash == sha256.Sum256(nil) {
			return c, errors.New("PROXY_KEY_SHA256 must be a separate client key digest of 64 hex characters")
		}
	}
	c.Origins = make(map[string]*url.URL)
	entries := strings.Split(os.Getenv("UPSTREAMS"), ",")
	if os.Getenv("UPSTREAMS") == "" && c.ProxyHash != [32]byte{} {
		entries = nil
	}
	for _, entry := range entries {
		name, raw, ok := strings.Cut(strings.TrimSpace(entry), "=")
		u, err := egress.Origin(raw)
		if !ok || !alias.MatchString(name) || err != nil || c.Origins[name] != nil || len(c.Origins) >= 32 {
			return c, errors.New("UPSTREAMS requires 1-32 unique alias=http(s)://public-host entries without paths or credentials")
		}
		c.Origins[name] = u
	}
	var body int
	for _, s := range []struct {
		key      string
		out      *int
		def, max int
	}{
		{"PORT", &c.Port, 10000, 65535}, {"RATE_LIMIT", &c.Rate, 100, 1000000}, {"BURST", &c.Burst, 200, 1000000},
		{"MAX_CONCURRENT", &c.Concurrency, 128, 4096}, {"MAX_BODY_BYTES", &body, 8388608, 1073741824},
	} {
		*s.out = s.def
		if raw, ok := os.LookupEnv(s.key); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > s.max {
				return c, fmt.Errorf("%s must be 1..%d", s.key, s.max)
			}
			*s.out = n
		}
	}
	c.MaxBody = int64(body)
	for _, s := range []struct {
		key           string
		out           *time.Duration
		def, min, max time.Duration
	}{
		{"REQUEST_TIMEOUT", &c.Timeout, 30 * time.Second, time.Second, 30 * time.Minute},
		{"PROBE_INTERVAL", &c.ProbeInterval, 30 * time.Second, 5 * time.Second, time.Hour},
	} {
		*s.out = s.def
		if raw, ok := os.LookupEnv(s.key); ok {
			v, err := time.ParseDuration(raw)
			if err != nil || v < s.min || v > s.max {
				return c, fmt.Errorf("%s must be %s..%s", s.key, s.min, s.max)
			}
			*s.out = v
		}
	}
	c.ProbePath = os.Getenv("PROBE_PATH")
	if c.ProbePath == "" {
		c.ProbePath = "/"
	}
	if !probeFormat.MatchString(c.ProbePath) || strings.Contains(c.ProbePath, "//") || strings.Contains(c.ProbePath, "..") || len(c.ProbePath) > 1024 {
		return c, errors.New("invalid PROBE_PATH")
	}
	return c, nil
}
