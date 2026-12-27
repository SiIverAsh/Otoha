package stream

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	hlsPlaylistTimeout     = 30 * time.Second
	hlsMaxBodyResumeTries  = 2
	hlsBodyResumeBaseDelay = 200 * time.Millisecond
)

var hlsURI = regexp.MustCompile(`URI="([^"]+)"`)

// ResolveHLSResource restricts child playlists, keys and segments to the stored
// manifest's origin and directory. Client input cannot turn this into an open proxy.
func ResolveHLSResource(manifest, resource string) (*url.URL, error) {
	root, err := url.Parse(manifest)
	if err != nil || root.Host == "" || root.User != nil || (root.Scheme != "https" && root.Scheme != "http") {
		return nil, fmt.Errorf("invalid manifest URL")
	}
	target := root
	if resource != "" {
		ref, e := url.Parse(resource)
		if e != nil {
			return nil, e
		}
		target = root.ResolveReference(ref)
	}
	dir := path.Dir(root.Path) + "/"
	clean := path.Clean(target.Path)
	if target.Scheme != root.Scheme || target.Host != root.Host || target.User != nil || strings.Contains(target.Path, "\\") || !strings.HasPrefix(clean, dir) {
		return nil, fmt.Errorf("HLS resource outside work directory")
	}
	return target, nil
}

func isHLSPlaylistPath(rawPath string) bool {
	return strings.HasSuffix(strings.ToLower(rawPath), ".m3u8")
}

func rewriteHLS(body, manifest, current, endpoint string) (string, error) {
	rewritten, _, err := rewriteHLSWithSegments(body, manifest, current, endpoint)
	return rewritten, err
}

func rewriteHLSWithSegments(body, manifest, current, endpoint string) (string, []string, error) {
	base, err := url.Parse(current)
	if err != nil {
		return "", nil, err
	}
	root, err := url.Parse(manifest)
	if err != nil {
		return "", nil, err
	}
	var workDirectory string
	if strings.HasPrefix(root.Path, "/s/") || strings.HasPrefix(root.Path, "/file/") {
		workDirectory = root.ResolveReference(&url.URL{Path: "."}).String()
	}
	rewrite := func(raw string) (string, *url.URL, error) {
		ref, e := url.Parse(raw)
		if e != nil {
			return "", nil, e
		}
		absolute := base.ResolveReference(ref).String()
		resolved, e := ResolveHLSResource(manifest, absolute)
		if e != nil {
			return "", nil, e
		}
		// A refresh can change the host and signature during playback.
		// Keep the browser link relative to the stored manifest.
		resource := absolute
		if workDirectory != "" {
			relative, ok := strings.CutPrefix(absolute, workDirectory)
			if !ok {
				return "", nil, fmt.Errorf("HLS resource outside work directory")
			}
			resource = "./" + relative
		}
		return endpoint + "?hls=" + url.QueryEscape(resource), resolved, nil
	}

	var segments []string
	hasByteRange := false
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.HasPrefix(trimmed, "#EXT-X-BYTERANGE") {
				hasByteRange = true
			}
			var rewriteErr error
			lines[i] = hlsURI.ReplaceAllStringFunc(line, func(attr string) string {
				m := hlsURI.FindStringSubmatch(attr)
				u, _, e := rewrite(m[1])
				if e != nil {
					rewriteErr = e
					return attr
				}
				return `URI="` + u + `"`
			})
			if rewriteErr != nil {
				return "", nil, rewriteErr
			}
			continue
		}
		rewritten, resolved, e := rewrite(trimmed)
		if e != nil {
			return "", nil, e
		}
		lines[i] = rewritten
		if !isHLSPlaylistPath(resolved.Path) {
			segments = append(segments, resolved.String())
		}
	}
	if hasByteRange {
		segments = nil
	}
	return strings.Join(lines, "\n"), segments, nil
}

func setHLSHeaders(req *http.Request, playlist bool) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Otoha/1.0)")
	req.Header.Set("Referer", "https://asmr18.fans/")
	req.Header.Set("Origin", "https://asmr18.fans")
	if !playlist {
		req.Header.Set("Accept-Encoding", "identity")
	}
}

func newHLSRedirectCheck(manifest string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		_, err := ResolveHLSResource(manifest, req.URL.String())
		return err
	}
}

func newHLSPlaylistClient(manifest string) func(*http.Transport) *http.Client {
	return func(tr *http.Transport) *http.Client {
		return &http.Client{
			Transport:     tr,
			Timeout:       hlsPlaylistTimeout,
			CheckRedirect: newHLSRedirectCheck(manifest),
		}
	}
}

func newHLSSegmentClient(manifest string) func(*http.Transport) *http.Client {
	return func(tr *http.Transport) *http.Client {
		return &http.Client{
			Transport:     tr,
			CheckRedirect: newHLSRedirectCheck(manifest),
		}
	}
}

// ProxyHLS proxies an ASMR18 HLS playlist or media resource while reusing pooled
// upstream connections and prefetching upcoming segments to prevent stalls.
func ProxyHLS(w http.ResponseWriter, r *http.Request, manifest, proxy string) error {
	err := proxyHLS(w, r, manifest, proxy, defaultTransports, defaultHLSCache)
	// Keep signed request URLs out of the handler's warning log.
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		return requestErr.Err
	}
	return err
}

func proxyHLS(
	w http.ResponseWriter,
	r *http.Request,
	manifest, proxy string,
	transports *transportPool,
	cache *hlsCache,
) error {
	target, err := ResolveHLSResource(manifest, r.URL.Query().Get("hls"))
	if err != nil {
		http.Error(w, "invalid HLS resource", http.StatusBadRequest)
		return err
	}

	method := http.MethodGet
	if r.Method == http.MethodHead {
		method = http.MethodHead
	}
	playlist := isHLSPlaylistPath(target.Path)
	canUseCache := cache != nil && !playlist && method == http.MethodGet &&
		r.Header.Get("Range") == "" && r.Header.Get("If-Range") == ""

	var cacheKey string
	if canUseCache {
		cacheKey = hlsCacheKey(proxy, manifest, target.String())
		entry, inflight := cache.lookup(cacheKey)
		if entry != nil {
			cache.schedulePrefetch(manifest, target.String(), proxy)
			return writeCachedHLSEntry(w, entry)
		}
		if inflight != nil {
			cache.schedulePrefetch(manifest, target.String(), proxy)
			served, serveErr := serveInflightHLS(r.Context(), w, inflight)
			cache.detachReader(inflight)
			if served {
				return serveErr
			}
		} else {
			cache.schedulePrefetch(manifest, target.String(), proxy)
		}
	}

	makeReq := func() (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(r.Context(), method, target.String(), nil)
		if reqErr != nil {
			return nil, reqErr
		}
		setHLSHeaders(req, playlist)
		if !playlist {
			for _, h := range []string{"Range", "If-Range"} {
				if v := r.Header.Get(h); v != "" {
					req.Header.Set(h, v)
				}
			}
		}
		return req, nil
	}

	makeClient := newHLSSegmentClient(manifest)
	if playlist {
		makeClient = newHLSPlaylistClient(manifest)
	}
	resp, err := transports.doWithRetry(r.Context(), proxy, makeClient, makeReq)
	if err != nil {
		http.Error(w, "upstream HLS request failed", http.StatusBadGateway)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, "upstream HLS resource unavailable", resp.StatusCode)
		return fmt.Errorf("HLS HTTP %d", resp.StatusCode)
	}

	if playlist {
		if method == http.MethodHead {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			return nil
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
		if readErr != nil || len(b) > 4<<20 || !strings.HasPrefix(strings.TrimSpace(string(b)), "#EXTM3U") {
			http.Error(w, "invalid HLS playlist", http.StatusBadGateway)
			return fmt.Errorf("invalid HLS playlist")
		}
		body, segments, rewriteErr := rewriteHLSWithSegments(string(b), manifest, resp.Request.URL.String(), r.URL.Path)
		if rewriteErr != nil {
			http.Error(w, "unsupported HLS resource", http.StatusBadGateway)
			return rewriteErr
		}
		if cache != nil && len(segments) > 0 {
			cache.recordPlaylist(manifest, segments)
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, err = io.WriteString(w, body)
		return err
	}

	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Content-Type"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if method == http.MethodHead {
		return nil
	}

	shouldCapture := canUseCache && resp.StatusCode == http.StatusOK && resp.ContentLength <= cache.maxEntryBytes
	var captured []byte
	if shouldCapture && resp.ContentLength > 0 {
		captured = make([]byte, 0, resp.ContentLength)
	}

	canResumeBody := resp.StatusCode == http.StatusOK &&
		resp.ContentLength > 0 &&
		strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes")
	expectedLen := resp.ContentLength
	validator := strings.TrimSpace(resp.Header.Get("ETag"))
	if validator == "" {
		validator = strings.TrimSpace(resp.Header.Get("Last-Modified"))
	}

	rc := http.NewResponseController(w)
	buf := make([]byte, hlsCopyChunkSize)
	body := resp.Body
	defer func() {
		if body != nil && body != resp.Body {
			_ = body.Close()
		}
	}()
	var written int64
	resumeAttempts := 0
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			written += int64(n)
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			_ = rc.Flush()
			if shouldCapture {
				if int64(len(captured)+n) <= cache.maxEntryBytes {
					captured = append(captured, buf[:n]...)
				} else {
					shouldCapture = false
					captured = nil
				}
			}
		}
		if readErr == nil {
			continue
		}
		if readErr == io.EOF && (!canResumeBody || written >= expectedLen) {
			break
		}
		if r.Context().Err() != nil || !canResumeBody || written >= expectedLen || resumeAttempts >= hlsMaxBodyResumeTries {
			if readErr == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return readErr
		}

		_ = body.Close()
		body = nil
		resumeAttempts++
		if sleepErr := sleepWithContext(r.Context(), hlsBodyResumeBaseDelay*time.Duration(resumeAttempts)); sleepErr != nil {
			return sleepErr
		}
		rangeHdr := fmt.Sprintf("bytes=%d-%d", written, expectedLen-1)
		resumeResp, resumeErr := transports.doWithRetry(r.Context(), proxy, newHLSSegmentClient(manifest), func() (*http.Request, error) {
			req, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
			if reqErr != nil {
				return nil, reqErr
			}
			setHLSHeaders(req, false)
			req.Header.Set("Range", rangeHdr)
			if validator != "" {
				req.Header.Set("If-Range", validator)
			}
			return req, nil
		})
		if resumeErr != nil {
			return resumeErr
		}
		if resumeResp.StatusCode != http.StatusPartialContent {
			_ = resumeResp.Body.Close()
			return fmt.Errorf("HLS resume HTTP %d", resumeResp.StatusCode)
		}
		start, end, ok := parseContentRangeBounds(resumeResp.Header.Get("Content-Range"))
		if !ok || start != written || end != expectedLen {
			_ = resumeResp.Body.Close()
			return fmt.Errorf("HLS resume unexpected Content-Range %q", resumeResp.Header.Get("Content-Range"))
		}
		body = resumeResp.Body
	}

	if shouldCapture && (expectedLen < 0 || int64(len(captured)) == expectedLen) {
		cache.put(&hlsCachedEntry{
			key:          cacheKey,
			contentType:  resp.Header.Get("Content-Type"),
			acceptRanges: resp.Header.Get("Accept-Ranges"),
			body:         captured,
			expiresAt:    cache.now().Add(cache.entryTTL),
		})
	}
	return nil
}
