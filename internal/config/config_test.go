package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("RELAY_TOKEN", strings.Repeat("a", 32))
	t.Setenv("UPSTREAMS", "api=https://api.example.org, docs=http://docs.example.org:8080")
	t.Setenv("PORT", "9843")
	t.Setenv("REQUEST_TIMEOUT", "15s")
	c, err := Load()
	if err != nil || c.Port != 9843 || c.Timeout != 15*time.Second || len(c.Origins) != 2 {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{"RELAY_TOKEN", "short"}, {"RELAY_TOKEN", strings.Repeat(" ", 32)}, {"PORT", "65536"},
		{"UPSTREAMS", ""}, {"UPSTREAMS", "api=http://10.0.0.1"}, {"UPSTREAMS", "api=http://secret:secret@example.org"},
		{"UPSTREAMS", "api=http://a.example,api=http://b.example"}, {"UPSTREAMS", "*=http://a.example"},
		{"REQUEST_TIMEOUT", "0s"}, {"PROBE_INTERVAL", "1s"}, {"PROBE_PATH", "//bad"}, {"MAX_BODY_BYTES", "0"},
		{"MAX_CONCURRENT", "-1"}, {"BURST", "0"}, {"RATE_LIMIT", "1.1"},
	} {
		t.Run(tc[0], func(t *testing.T) {
			t.Setenv(tc[0], tc[1])
			if _, err := Load(); err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatal("expected sanitized error", err)
			}
		})
	}
}
