package relay

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHopHeaders(t *testing.T) {
	src := http.Header{"Connection": {"Range, Content-Security-Policy"}, "Range": {"bytes=0-1"}, "Accept": {"text/plain"}}
	dst := http.Header{"Content-Security-Policy": {"sandbox"}}
	copyHeaders(dst, src, requestHeaders)
	if dst.Get("Accept") != "text/plain" || dst.Get("Range") != "" || dst.Get("Content-Security-Policy") != "sandbox" {
		t.Fatal(dst)
	}
}
func TestAuthLimitsAreSeparate(t *testing.T) {
	s := New(settings())
	defer s.Close()
	check := func(values []string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/stats", nil)
		r.Header["Authorization"] = values
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("got %d, expected %d", rec.Code, want)
		}
	}
	token := "Bearer " + credential
	s.failures = newBucket(1, 1)
	check([]string{token, token}, 401)
	check(nil, 429)
	check([]string{token}, 200)
	s.failures.last = time.Now().Add(-2 * time.Second)
	check(nil, 401)
}
func TestHistoryBounded(t *testing.T) {
	s := New(settings())
	defer s.Close()
	for i := 0; i < 50; i++ {
		s.stats.last = time.Now().Add(-time.Second)
		s.stats.download.Add(100)
		s.stats.sample()
	}
	v := s.stats.snapshot(0)
	if len(v.History) != 30 || v.History[29].Down <= 0 {
		t.Fatal(v.History)
	}
}
