package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// serveWithBodyTimeout runs h behind LimitBodyReadTime and reports the error
// the body read finished with.
func serveWithBodyTimeout(t *testing.T, timeout time.Duration) (*httptest.Server, <-chan error) {
	t.Helper()
	readErr := make(chan error, 1)
	srv := httptest.NewServer(LimitBodyReadTime(timeout)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(io.Discard, r.Body)
		readErr <- err
	})))
	t.Cleanup(srv.Close)
	return srv, readErr
}

// TestLimitBodyReadTime_CutsSlowBody checks that a body which outlives the
// timeout fails the read with a deadline error, which is what the upload
// handlers turn into a 408.
func TestLimitBodyReadTime_CutsSlowBody(t *testing.T) {
	srv, readErr := serveWithBodyTimeout(t, 150*time.Millisecond)

	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	req, err := http.NewRequest(http.MethodPost, srv.URL, pr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// One byte every 50ms keeps the body open well past the deadline.
		for range 40 {
			if _, err := pw.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	go func() { _, _ = srv.Client().Do(req) }() //nolint:errcheck

	select {
	case err := <-readErr:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected the body read to fail with a deadline error, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not return after the deadline")
	}
	<-done
}

// TestLimitBodyReadTime_DeliversFastBody checks that a body sent inside the
// timeout reaches the handler intact.
func TestLimitBodyReadTime_DeliversFastBody(t *testing.T) {
	srv, readErr := serveWithBodyTimeout(t, 5*time.Second)

	resp, err := srv.Client().Post(srv.URL, "text/plain", strings.NewReader("body"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()

	select {
	case err := <-readErr:
		if err != nil {
			t.Fatalf("expected the body read to succeed, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not return")
	}
}
