package relay

import (
	"fmt"
	"io"
	"net/http"
	"runtime"
	"testing"
)

// Benchmark both HTTP hops, including the client, relay and origin allocations.
func benchmarkRelay(b *testing.B, size, parallelism int) {
	c := settings()
	c.Concurrency = max(c.Concurrency, runtime.GOMAXPROCS(0)*parallelism)
	payload := make([]byte, size)
	f := setup(b, c, func(w http.ResponseWriter, r *http.Request) { w.Write(payload) })
	one := func() {
		res, err := f.call("GET", "/relay/api/data", nil)
		if err != nil {
			b.Error(err)
			return
		}
		n, err := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if err != nil || int(n) != size || res.StatusCode != 200 {
			b.Errorf("status=%d bytes=%d err=%v", res.StatusCode, n, err)
		}
	}
	one()
	b.ReportAllocs()
	b.SetBytes(int64(size))
	b.ResetTimer()
	if parallelism == 0 {
		for range b.N {
			one()
		}
	} else {
		b.SetParallelism(parallelism)
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				one()
			}
		})
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
}
func BenchmarkLatency(b *testing.B)    { benchmarkRelay(b, 64, 0) }
func BenchmarkThroughput(b *testing.B) { benchmarkRelay(b, 1<<20, 1) }
func BenchmarkConcurrency(b *testing.B) {
	for _, p := range []int{1, 4} {
		b.Run(fmt.Sprintf("%dxGOMAXPROCS", p), func(b *testing.B) { benchmarkRelay(b, 1024, p) })
	}
}
func BenchmarkMemory(b *testing.B) {
	for _, size := range []int{1024, 4 << 20} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) { benchmarkRelay(b, size, 0) })
	}
}
