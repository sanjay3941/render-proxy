package tunnel

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const TargetHeader = "X-Relay-Target"

type socket struct {
	net.Conn
	ws *websocket.Conn
}

func Wrap(ctx context.Context, ws *websocket.Conn) net.Conn {
	c := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(1 << 20)
	return &socket{c, ws}
}

func (s *socket) Close() error { return s.ws.CloseNow() }

var pool = sync.Pool{New: func() any { return new([32 << 10]byte) }}

// Bridge owns both connections. Closing either end interrupts the other copy.
// Refresh one shared deadline on activity, including one-way downloads.
func Bridge(a, b net.Conn, fromA io.Reader, up, down *atomic.Uint64) {
	var next atomic.Int64
	refresh := func() {
		now := time.Now()
		if old := next.Load(); now.Unix() >= old && next.CompareAndSwap(old, now.Unix()+10) {
			expires := now.Add(3 * time.Minute)
			a.SetDeadline(expires)
			b.SetDeadline(expires)
		}
	}
	refresh()
	copyStream := func(dst net.Conn, src io.Reader, count *atomic.Uint64) {
		buf := pool.Get().(*[32 << 10]byte)
		defer pool.Put(buf)
		for {
			n, err := src.Read(buf[:])
			if n > 0 {
				refresh()
				written, e := dst.Write(buf[:n])
				if count != nil {
					count.Add(uint64(written))
				}
				if e != nil || written != n {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	done := make(chan struct{}, 2)
	go func() { copyStream(b, fromA, up); done <- struct{}{} }()
	go func() { copyStream(a, b, down); done <- struct{}{} }()
	<-done
	a.Close()
	b.Close()
	<-done
}
