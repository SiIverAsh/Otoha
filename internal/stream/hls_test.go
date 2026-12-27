package stream

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHLSManifestVariantKeyAndRangeProxy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/work/master.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\nsub/audio.m3u8\n")
		case "/work/sub/audio.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"../key.bin\"\n#EXTINF:10,\na.ts\n#EXT-X-ENDLIST\n")
		case "/work/sub/a.ts":
			if r.Header.Get("Range") != "bytes=0-187" {
				t.Error("missing Range")
			}
			w.Header().Set("Content-Range", "bytes 0-187/1000")
			w.WriteHeader(206)
			w.Write(make([]byte, 188))
		case "/work/key.bin":
			w.Write([]byte("test-key"))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	manifest := upstream.URL + "/work/master.m3u8"
	request := func(resource string, withRange bool) *httptest.ResponseRecorder {
		target := "/api/stream/42"
		if resource != "" {
			target += "?hls=" + url.QueryEscape(resource)
		}
		r := httptest.NewRequest("GET", target, nil)
		if withRange {
			r.Header.Set("Range", "bytes=0-187")
		}
		w := httptest.NewRecorder()
		if err := ProxyHLS(w, r, manifest, ""); err != nil {
			t.Fatal(err)
		}
		return w
	}
	master := request("", false)
	if master.Code != 200 || !strings.Contains(master.Header().Get("Content-Type"), "mpegurl") {
		t.Fatal(master)
	}
	var variant string
	for _, l := range strings.Split(master.Body.String(), "\n") {
		if strings.HasPrefix(l, "/api/") {
			u, _ := url.Parse(l)
			variant = u.Query().Get("hls")
		}
	}
	if variant != upstream.URL+"/work/sub/audio.m3u8" {
		t.Fatal(variant)
	}
	media := request(variant, false)
	body := media.Body.String()
	if !strings.Contains(body, "URI=\"/api/stream/42?hls=") || strings.Contains(body, "\na.ts\n") {
		t.Fatal(body)
	}
	segment := request(upstream.URL+"/work/sub/a.ts", true)
	if segment.Code != 206 || segment.Body.Len() != 188 || segment.Header().Get("Content-Range") == "" {
		t.Fatal(segment)
	}
}

func TestHLSRejectsCrossOriginAndTraversal(t *testing.T) {
	root := "https://cdn3.cloudintech.net/file/RJ123456/main.m3u8"
	for _, raw := range []string{"https://localhost/private", "https://cdn3.cloudintech.net/secret.ts", "../other/a.ts", "%2e%2e/other.ts", "https://user@cdn3.cloudintech.net/file/RJ123456/a.ts", "https://cdn3.cloudintech.net:443/file/RJ123456/a.ts"} {
		if _, err := ResolveHLSResource(root, raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := rewriteHLS("#EXTM3U\nhttps://evil.test/segment.ts\n", root, root, "/api/stream/1"); err == nil {
		t.Fatal("accepted cross-origin manifest resource")
	}
}

func TestSignedHLSResourcesFollowRefreshedDirectory(t *testing.T) {
	const original = "https://cdn3.cloudintech.net/s/old-token/1900000000/RJ123456/"
	const renewed = "https://hls.asmr18.fans/s/new-token/1900000020/RJ123456/"
	const manifest = original + "master.m3u8"
	const endpoint = "/api/stream/42"
	check := func(link, want string) {
		t.Helper()
		local, err := url.Parse(link)
		if err != nil || local.Path != endpoint || strings.Contains(link, "old-token") {
			t.Fatalf("invalid local HLS link %q: %v", link, err)
		}
		target, err := ResolveHLSResource(renewed+"master.m3u8", local.Query().Get("hls"))
		if err != nil || target.String() != renewed+want {
			t.Fatalf("refreshed resource = %v, %v, want %s", target, err, renewed+want)
		}
	}
	for _, source := range []string{manifest, "https://cdn3.cloudintech.net/file/RJ123456/master.m3u8"} {
		master, err := rewriteHLS("#EXTM3U\nsub/audio.m3u8", source, source, endpoint)
		if err != nil {
			t.Fatal(err)
		}
		check(strings.TrimPrefix(master, "#EXTM3U\n"), "sub/audio.m3u8")
	}

	body := "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"../key.bin\"\na+b.ts?part=1"
	media, segments, err := rewriteHLSWithSegments(body, manifest, original+"sub/audio.m3u8", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 1 || segments[0] != original+"sub/a+b.ts?part=1" {
		t.Fatalf("prefetch must retain the current absolute URL: %v", segments)
	}
	key := hlsURI.FindStringSubmatch(media)
	if key == nil {
		t.Fatal("missing rewritten key")
	}
	check(key[1], "key.bin")
	check(strings.Split(media, "\n")[2], "sub/a+b.ts?part=1")
	if _, err := rewriteHLS("#EXTM3U\n"+renewed+"other.ts", manifest, manifest, endpoint); err == nil {
		t.Fatal("accepted an unrelated directory from the playlist")
	}
}

func TestHLSReusesTransportAndPrefetchesUpcomingSegments(t *testing.T) {
	seg1Body := bytes.Repeat([]byte("A"), 1024)
	seg2Part1 := bytes.Repeat([]byte("B"), 512)
	seg2Part2 := bytes.Repeat([]byte("C"), 512)
	seg2Full := append(append([]byte(nil), seg2Part1...), seg2Part2...)
	seg3Body := bytes.Repeat([]byte("D"), 1024)

	seg2Started := make(chan struct{})
	releaseSeg2 := make(chan struct{})
	var seg2StartedOnce sync.Once
	var hits sync.Map
	recordHit := func(path string) int32 {
		val, _ := hits.LoadOrStore(path, new(atomic.Int32))
		return val.(*atomic.Int32).Add(1)
	}
	hitCount := func(path string) int32 {
		val, ok := hits.Load(path)
		if !ok {
			return 0
		}
		return val.(*atomic.Int32).Load()
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordHit(r.URL.Path)
		switch r.URL.Path {
		case "/work/main.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXTINF:10,\nseg1.ts\n#EXTINF:10,\nseg2.ts\n#EXTINF:10,\nseg3.ts\n#EXT-X-ENDLIST\n")
		case "/work/seg1.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			w.Header().Set("Content-Length", strconv.Itoa(len(seg1Body)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(seg1Body)
			}
		case "/work/seg2.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			w.Header().Set("Content-Length", strconv.Itoa(len(seg2Full)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(seg2Part1)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			seg2StartedOnce.Do(func() { close(seg2Started) })
			select {
			case <-releaseSeg2:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(seg2Part2)
		case "/work/seg3.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			w.Header().Set("Content-Length", strconv.Itoa(len(seg3Body)))
			_, _ = w.Write(seg3Body)
		default:
			http.NotFound(w, r)
		}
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
	cache := newHLSCache(pool)
	defer func() {
		cache.cancelAllPrefetches()
		if builtTransport != nil {
			builtTransport.CloseIdleConnections()
		}
	}()

	manifest := upstream.URL + "/work/main.m3u8"
	doReq := func(method, resource string) *httptest.ResponseRecorder {
		target := "/api/stream/7"
		if resource != "" {
			target += "?hls=" + url.QueryEscape(resource)
		}
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		if err := proxyHLS(rec, req, manifest, "", pool, cache); err != nil {
			t.Fatalf("%s %s: %v", method, resource, err)
		}
		return rec
	}

	// 1. Fetch playlist (no segments prefetched yet).
	playlistRec := doReq(http.MethodGet, "")
	if playlistRec.Code != http.StatusOK {
		t.Fatalf("playlist status = %d", playlistRec.Code)
	}
	if hitCount("/work/seg1.ts") != 0 {
		t.Fatalf("playlist fetch should not prefetch segments, got %d hits", hitCount("/work/seg1.ts"))
	}

	// 2. HEAD on seg1 returns headers without body and does not poison cache.
	headRec := doReq(http.MethodHead, upstream.URL+"/work/seg1.ts")
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD seg1 got code=%d body=%d", headRec.Code, headRec.Body.Len())
	}

	// 3. GET seg1 triggers background prefetch of seg2 (in-flight) and seg3.
	seg1Rec := doReq(http.MethodGet, upstream.URL+"/work/seg1.ts")
	if !bytes.Equal(seg1Rec.Body.Bytes(), seg1Body) {
		t.Fatalf("seg1 body mismatch")
	}

	// Wait until seg2 prefetch has started streaming its first chunk.
	select {
	case <-seg2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for seg2 prefetch")
	}

	// 4. Request seg2 while its prefetch is in flight; it must share the in-flight download.
	seg2Done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		seg2Done <- doReq(http.MethodGet, upstream.URL+"/work/seg2.ts")
	}()
	time.Sleep(30 * time.Millisecond)
	close(releaseSeg2)

	var seg2Rec *httptest.ResponseRecorder
	select {
	case seg2Rec = <-seg2Done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for shared in-flight seg2 response")
	}
	if !bytes.Equal(seg2Rec.Body.Bytes(), seg2Full) {
		t.Fatalf("seg2 body mismatch: got %d want %d", seg2Rec.Body.Len(), len(seg2Full))
	}

	// 5. Wait briefly for seg3 prefetch to commit, then verify seg3 and re-requested seg1 hit cache.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		key := hlsCacheKey("", manifest, upstream.URL+"/work/seg3.ts")
		if entry, _ := cache.lookup(key); entry != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	seg3Rec := doReq(http.MethodGet, upstream.URL+"/work/seg3.ts")
	if !bytes.Equal(seg3Rec.Body.Bytes(), seg3Body) {
		t.Fatalf("seg3 body mismatch")
	}
	seg1Again := doReq(http.MethodGet, upstream.URL+"/work/seg1.ts")
	if !bytes.Equal(seg1Again.Body.Bytes(), seg1Body) {
		t.Fatalf("cached seg1 body mismatch")
	}

	if got := hitCount("/work/seg2.ts"); got != 1 {
		t.Fatalf("expected seg2 to be fetched once upstream via shared prefetch, got %d", got)
	}
	if got := hitCount("/work/seg3.ts"); got != 1 {
		t.Fatalf("expected seg3 to be fetched once upstream via prefetch cache, got %d", got)
	}
	// seg1 had 1 HEAD + 1 GET; third request was served from cache.
	if got := hitCount("/work/seg1.ts"); got != 2 {
		t.Fatalf("expected seg1 upstream hits = 2 (HEAD + initial GET), got %d", got)
	}
	if got := transportBuilds.Load(); got != 1 {
		t.Fatalf("expected pooled transport to be built once, got %d", got)
	}
	if builtTransport == nil || !builtTransport.ForceAttemptHTTP2 || builtTransport.MaxIdleConnsPerHost < streamMaxIdleConnsPerHost {
		t.Fatalf("expected HTTP/2 and enlarged per-host idle pool on streaming transport")
	}
}

func TestHLSRetriesTransientUpstream502AndConfiguresHTTP2Ping(t *testing.T) {
	segBody := bytes.Repeat([]byte("Z"), 2048)
	var attempts atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/work/main.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXTINF:10,\nseg47.ts\n#EXT-X-ENDLIST\n")
		case "/work/seg47.ts":
			if attempts.Add(1) <= 2 {
				http.Error(w, "origin hiccup", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "video/mp2t")
			w.Header().Set("Content-Length", strconv.Itoa(len(segBody)))
			_, _ = w.Write(segBody)
		default:
			http.NotFound(w, r)
		}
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
	cache := newHLSCache(pool)
	defer func() {
		cache.cancelAllPrefetches()
		if builtTransport != nil {
			builtTransport.CloseIdleConnections()
		}
	}()

	manifest := upstream.URL + "/work/main.m3u8"
	req := httptest.NewRequest(http.MethodGet, "/api/stream/310?hls="+url.QueryEscape(upstream.URL+"/work/seg47.ts"), nil)
	rec := httptest.NewRecorder()
	if err := proxyHLS(rec, req, manifest, "", pool, cache); err != nil {
		t.Fatalf("proxyHLS after transient 502: %v", err)
	}
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), segBody) {
		t.Fatalf("unexpected response: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("upstream attempts = %d, want 3", got)
	}
	if got := transportBuilds.Load(); got != 1 {
		t.Fatalf("HTTP 502 should reuse warm transport, got %d builds", got)
	}
	if builtTransport == nil || builtTransport.HTTP2 == nil ||
		builtTransport.HTTP2.SendPingTimeout <= 0 || builtTransport.HTTP2.PingTimeout <= 0 {
		t.Fatalf("expected HTTP/2 idle PING health checks to be enabled")
	}
	if builtTransport.ResponseHeaderTimeout > streamResponseHeaderTimeout {
		t.Fatalf("ResponseHeaderTimeout = %v, want <= %v", builtTransport.ResponseHeaderTimeout, streamResponseHeaderTimeout)
	}
}

func TestHLSResumesMidSegmentDrop(t *testing.T) {
	segBody := make([]byte, 1024)
	for i := range segBody {
		segBody[i] = byte((i*13 + 5) & 0xFF)
	}
	const cutoff = 512

	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/work/seg47.ts" {
			http.NotFound(w, r)
			return
		}
		if attempts.Add(1) == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not support hijacking")
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			defer conn.Close()
			fmt.Fprintf(rw,
				"HTTP/1.1 200 OK\r\nContent-Type: video/mp2t\r\nAccept-Ranges: bytes\r\nETag: \"seg47\"\r\nContent-Length: %d\r\n\r\n",
				len(segBody),
			)
			_, _ = rw.Write(segBody[:cutoff])
			_ = rw.Flush()
			return
		}
		if got := r.Header.Get("Range"); got != fmt.Sprintf("bytes=%d-%d", cutoff, len(segBody)-1) {
			t.Errorf("resume Range = %q", got)
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		if got := r.Header.Get("If-Range"); got != `"seg47"` {
			t.Errorf("resume If-Range = %q", got)
		}
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", cutoff, len(segBody)-1, len(segBody)))
		w.Header().Set("Content-Length", strconv.Itoa(len(segBody)-cutoff))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(segBody[cutoff:])
	}))
	defer upstream.Close()

	var builtTransport *http.Transport
	pool := newTransportPool(func(proxyURL string) (*http.Transport, error) {
		tr, err := buildStreamingTransport(proxyURL)
		builtTransport = tr
		return tr, err
	})
	cache := newHLSCache(pool)
	defer func() {
		cache.cancelAllPrefetches()
		if builtTransport != nil {
			builtTransport.CloseIdleConnections()
		}
	}()

	manifest := upstream.URL + "/work/main.m3u8"
	segURL := upstream.URL + "/work/seg47.ts"
	req := httptest.NewRequest(http.MethodGet, "/api/stream/310?hls="+url.QueryEscape(segURL), nil)
	rec := httptest.NewRecorder()
	if err := proxyHLS(rec, req, manifest, "", pool, cache); err != nil {
		t.Fatalf("proxyHLS resume: %v", err)
	}
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), segBody) {
		t.Fatalf("resumed HLS segment mismatch: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("upstream attempts = %d, want 2", got)
	}
	// Verify completed segment was cached and serves without hitting upstream again.
	req2 := httptest.NewRequest(http.MethodGet, "/api/stream/310?hls="+url.QueryEscape(segURL), nil)
	rec2 := httptest.NewRecorder()
	if err := proxyHLS(rec2, req2, manifest, "", pool, cache); err != nil {
		t.Fatalf("cached proxyHLS: %v", err)
	}
	if !bytes.Equal(rec2.Body.Bytes(), segBody) || attempts.Load() != 2 {
		t.Fatalf("expected resumed segment to be served from cache")
	}
}
