package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"relay/internal/config"
)

func TestStartupRejectsMissingToken(t *testing.T) {
	t.Setenv("RELAY_TOKEN", "")
	if err := run(); err == nil {
		t.Fatal("missing token accepted")
	}
}

func TestServeAndShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, config.Config{Timeout: time.Second, ProbeInterval: 30 * time.Second, Concurrency: 1}, ln)
	}()
	client := http.Client{Timeout: 3 * time.Second}
	res, err := client.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}
