package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"relay/internal/desktop"
)

const address = "127.0.0.1:18787"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	initKey := flag.Bool("init", false, "Create a device key or print its existing public digest")
	pair := flag.String("pair", "", "Verify and save the HTTPS Render URL")
	check := flag.Bool("check", false, "Check the pairing without starting the proxy")
	system := flag.Bool("system", false, "Temporarily use this proxy for Windows web traffic")
	restore := flag.Bool("restore", false, "Restore saved Windows proxy settings after an interruption")
	stop := flag.Bool("stop", false, "Stop this user's running proxy")
	flag.Parse()
	dir, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "RenderPersonalProxy")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	backup := filepath.Join(dir, "previous.json")
	if *restore {
		return restoreSettings(backup)
	}
	eventName, err := windows.UTF16PtrFromString("Local\\RenderPersonalProxyStop18787")
	if err != nil {
		return err
	}
	if *stop {
		event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, eventName)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return restoreSettings(backup)
		}
		if err != nil {
			return err
		}
		defer windows.CloseHandle(event)
		return windows.SetEvent(event)
	}
	key, err := loadKey(filepath.Join(dir, "device.dpapi"), *initKey)
	if err != nil {
		return err
	}
	if *initKey {
		fmt.Printf("%x\n", sha256.Sum256([]byte(key)))
		return nil
	}
	path := filepath.Join(dir, "service.txt")
	endpoint, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	server := strings.TrimSpace(string(endpoint))
	if *pair != "" {
		if server != "" && server != *pair {
			return errors.New("device already paired with another service")
		}
		server = *pair
	}
	if server == "" {
		return errors.New("run -init and -pair first")
	}
	c, err := desktop.New(server, key)
	if err != nil {
		return err
	}
	log.Print("Checking Render connection. A sleeping free service may take a minute.")
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	if err = c.Check(ctx); err != nil {
		return err
	}
	if *pair != "" {
		return os.WriteFile(path, []byte(server), 0600)
	}
	if *check {
		log.Print("Device authenticated")
		return nil
	}
	ln, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	defer ln.Close()
	event, err := windows.CreateEvent(nil, 1, 0, eventName)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, os.Interrupt)
	defer signal.Stop(stopCh)
	stopped := make(chan struct{})
	go func() { windows.WaitForSingleObject(event, windows.INFINITE); close(stopped) }()
	srv := http.Server{Handler: c, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 << 10}
	failure := make(chan error, 1)
	go func() { failure <- srv.Serve(ln) }()
	defer srv.Close()
	if *system {
		if err = enableSettings(backup); err != nil {
			return err
		}
		log.Print("Windows web proxy enabled for this user.")
	}
	log.Print("Listening on http://" + address + " • Press Ctrl+C or run Stop Proxy.cmd to stop.")
	select {
	case <-stopCh:
	case <-stopped:
	case err = <-failure:
	}
	if *system {
		return errors.Join(err, restoreSettings(backup))
	}
	return err
}

// Only the Windows account that paired the client should be able to unseal it.
func loadKey(path string, create bool) (string, error) {
	blob, err := os.ReadFile(path)
	if os.IsNotExist(err) && create {
		raw := make([]byte, 32)
		if _, err = rand.Read(raw); err != nil {
			return "", err
		}
		blob, err = protect(raw, true)
		if err != nil {
			return "", err
		}
		if err = createFile(path, blob); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	raw, err := protect(blob, false)
	if err != nil || len(raw) != 32 {
		return "", errors.New("unable to unlock this device key")
	}
	return hex.EncodeToString(raw), nil
}

func createFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(b)
	if n != len(b) && err == nil {
		err = io.ErrShortWrite
	}
	return errors.Join(err, f.Close())
}

func protect(b []byte, seal bool) ([]byte, error) {
	if len(b) == 0 || len(b) > 65536 {
		return nil, errors.New("invalid key file")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
