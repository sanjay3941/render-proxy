package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"relay/internal/config"
	"relay/internal/relay"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "0.0.0.0:"+strconv.Itoa(c.Port))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, c, listener)
}

func serve(parent context.Context, c config.Config, listener net.Listener) error {
	ctx, stop := context.WithCancel(parent)
	app := relay.New(c)
	defer app.Close()
	srv := &http.Server{
		Handler: app, ConnState: app.ConnState,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: c.Timeout + 5*time.Second,
		WriteTimeout: c.Timeout + 5*time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	done := make(chan struct{})
	go func() { app.Monitor(ctx); close(done) }()
	defer func() { stop(); <-done }()
	errs := make(chan error, 1)
	go func() { errs <- srv.Serve(listener) }()
	log.Printf("relay listening on %s with %d configured service(s)", listener.Addr(), len(c.Origins))
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			srv.Close()
			return err
		}
	}
	return nil
}
