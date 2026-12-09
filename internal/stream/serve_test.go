package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRangeStreaming206PartialContent(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "01 本編.wav")

	payload := make([]byte, 4096)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xFF)
	}
	if err := os.WriteFile(wavPath, payload, 0o644); err != nil {
		t.Fatalf("write wav: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = ServeAudioFile(w, r, wavPath)
	}))
	defer srv.Close()

	// §12: Range 100-200 must return 206 Partial Content and exact bytes [100:201]
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/stream/1", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Range", "bytes=100-200")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "audio/wav" {
		t.Fatalf("expected Content-Type audio/wav, got %q", ct)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	want := payload[100:201]
	if !bytes.Equal(body, want) {
		t.Fatalf("range bytes mismatch: got len=%d, want len=%d", len(body), len(want))
	}

	// Verify MIME map (§7)
	mimeCases := map[string]string{
		"a.wav":  "audio/wav",
		"a.flac": "audio/flac",
		"a.m4a":  "audio/mp4",
		"a.mp4":  "audio/mp4",
		"a.opus": "audio/ogg",
		"a.ogg":  "audio/ogg",
		"a.mp3":  "audio/mpeg",
		"a.webm": "audio/webm",
	}
	for name, wantMime := range mimeCases {
		if got := ContentTypeForExt(name); got != wantMime {
			t.Errorf("ContentTypeForExt(%q) = %q, want %q", name, got, wantMime)
		}
	}
}

func TestProxyRemoteAudioReusesTransportAndResumesDroppedStream(t *testing.T) {
	payload := make([]byte, 192*1024)
	for i := range payload {
		payload[i] = byte((i*17 + 3) & 0xFF)
	}
	const cutoff = 64 * 1024

	var attempts atomic.Int32
	var seenIfRange string
	var mu sync.Mutex

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			// Write full Content-Length headers, send the first chunk, then abruptly drop the socket.
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("upstream ResponseWriter does not support hijacking")
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			defer conn.Close()
			fmt.Fprintf(rw,
				"HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nAccept-Ranges: bytes\r\nETag: \"v1\"\r\nContent-Length: %d\r\n\r\n",
				len(payload),
			)
			_, _ = rw.Write(payload[:cutoff])
			_ = rw.Flush()
			return
		}

		mu.Lock()
		seenIfRange = r.Header.Get("If-Range")
		mu.Unlock()
		wantRange := fmt.Sprintf("bytes=%d-%d", cutoff, len(payload)-1)
		if got := r.Header.Get("Range"); got != wantRange {
			t.Errorf("resume Range = %q, want %q", got, wantRange)
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", cutoff, len(payload)-1, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)-cutoff))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[cutoff:])
	}))
	defer upstream.Close()

	var transportBuilds atomic.Int32
	var builtTransport *http.Transport
	pool := newTransportPool(func(proxyURL string) (*http.Transport, error) {
		transportBuilds.Add(1)
		tr, err := buildStreamingTransport(proxyURL)
		builtTransport = tr
		return tr, err
	})
	defer func() {
		if builtTransport != nil {
			builtTransport.CloseIdleConnections()
		}
	}()

	req := httptest.NewRequest(http.MethodGet, "/api/stream/10", nil)
	rec := httptest.NewRecorder()
	if err := proxyRemoteAudio(rec, req, upstream.URL+"/track.mp3", "track.mp3", "", pool); err != nil {
		t.Fatalf("proxyRemoteAudio: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("streamed bytes mismatch: got len=%d, want len=%d", rec.Body.Len(), len(payload))
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("upstream attempts = %d, want 2 (initial + 1 resume)", got)
	}
	mu.Lock()
	gotIfRange := seenIfRange
	mu.Unlock()
	if gotIfRange != `"v1"` {
		t.Fatalf("resume If-Range = %q, want %q", gotIfRange, `"v1"`)
	}
	if got := transportBuilds.Load(); got != 1 {
		t.Fatalf("expected pooled transport to be built once, got %d", got)
	}
}

func TestTransportPoolRetriesOnceAfterStaleTransportError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	var builds atomic.Int32
	var transports []*http.Transport
	pool := newTransportPool(func(proxyURL string) (*http.Transport, error) {
		n := builds.Add(1)
		tr, err := buildStreamingTransport(proxyURL)
		if err != nil {
			return nil, err
		}
		if n == 1 {
			tr.DialContext = func(_ context.Context, _, _ string) (net.Conn, error) {
				return nil, errors.New("simulated stale proxy")
			}
		}
		transports = append(transports, tr)
		return tr, nil
	})
	defer func() {
		for _, tr := range transports {
			tr.CloseIdleConnections()
		}
	}()

	req := httptest.NewRequest(http.MethodGet, "/api/stream/11", nil)
	rec := httptest.NewRecorder()
	if err := proxyRemoteAudio(rec, req, upstream.URL+"/track.mp3", "track.mp3", "", pool); err != nil {
		t.Fatalf("proxyRemoteAudio retry failed: %v", err)
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("unexpected response: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("expected 2 transport builds (failed + fresh retry), got %d", got)
	}
}
