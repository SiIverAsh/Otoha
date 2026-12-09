package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	remoteChunkSize         = 64 * 1024
	remoteReadAheadChunks   = 32 // 2 MiB decoupled read-ahead buffer per stream
	remoteMaxResumeAttempts = 3
	remoteResumeBaseDelay   = 200 * time.Millisecond
)

var remoteChunkPool = sync.Pool{
	New: func() any {
		buf := make([]byte, remoteChunkSize)
		return &buf
	},
}

// ContentTypeForExt returns the exact MIME type specified in §7 for native browser decoding.
func ContentTypeForExt(nameOrPath string) string {
	switch strings.ToLower(filepath.Ext(nameOrPath)) {
	case ".wav":
		return "audio/wav"
	case ".flac":
		return "audio/flac"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg":
		return "audio/ogg"
	case ".opus":
		return "audio/ogg"
	case ".webm", ".weba":
		return "audio/webm"
	default:
		return "application/octet-stream"
	}
}

// ServeAudioFile streams a local audio file with full HTTP Range / 206 Partial Content support
// via stdlib http.ServeContent without transcoding or loading the entire file into memory (§7).
func ServeAudioFile(w http.ResponseWriter, r *http.Request, absPath string) error {
	f, err := os.Open(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "audio file not found", http.StatusNotFound)
			return err
		}
		http.Error(w, "failed to open audio file", http.StatusInternalServerError)
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		http.Error(w, "failed to stat audio file", http.StatusInternalServerError)
		return err
	}
	if st.IsDir() {
		http.Error(w, "invalid audio target", http.StatusBadRequest)
		return errors.New("stream target is a directory")
	}

	w.Header().Set("Content-Type", ContentTypeForExt(absPath))
	// http.ServeContent sets Accept-Ranges: bytes, Content-Range, 206 Partial Content,
	// and streams using bounded io.CopyN buffers without buffering the entire file in RAM.
	http.ServeContent(w, r, filepath.Base(absPath), st.ModTime(), f)
	return nil
}

func setRemoteAudioHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Otoha/1.0; +https://github.com/SiIverAsh/Otoha)")
	req.Header.Set("Referer", "https://asmr.one/")
	req.Header.Set("Origin", "https://asmr.one")
	req.Header.Set("Accept-Encoding", "identity")
}

func newRemoteAudioClient(tr *http.Transport) *http.Client {
	return &http.Client{Transport: tr}
}

// ProxyRemoteAudio streams a remote audio URL (e.g. from asmr.one) while forwarding HTTP Range
// headers, reusing pooled upstream connections, buffering ahead, and seamlessly resuming dropped
// upstream byte ranges so playback does not stall.
func ProxyRemoteAudio(w http.ResponseWriter, r *http.Request, remoteURL, nameOrPath, proxyURL string) error {
	return proxyRemoteAudio(w, r, remoteURL, nameOrPath, proxyURL, defaultTransports)
}

func proxyRemoteAudio(
	w http.ResponseWriter,
	r *http.Request,
	remoteURL, nameOrPath, proxyURL string,
	transports *transportPool,
) error {
	method := http.MethodGet
	if r.Method == http.MethodHead {
		method = http.MethodHead
	}

	streamCtx, cancelStream := context.WithCancel(r.Context())
	defer cancelStream()

	makeReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(streamCtx, method, remoteURL, nil)
		if err != nil {
			return nil, err
		}
		setRemoteAudioHeaders(req)
		for _, hdr := range []string{"Range", "If-Range", "If-Modified-Since"} {
			if v := r.Header.Get(hdr); v != "" {
				req.Header.Set(hdr, v)
			}
		}
		return req, nil
	}

	resp, err := transports.doWithRetry(streamCtx, proxyURL, newRemoteAudioClient, makeReq)
	if err != nil {
		http.Error(w, "upstream audio stream failed", http.StatusBadGateway)
		return err
	}

	for _, hdr := range []string{"Accept-Ranges", "Content-Range", "Content-Length", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" || strings.HasPrefix(ct, "application/octet-stream") {
		ct = ContentTypeForExt(nameOrPath)
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)

	if method == http.MethodHead {
		_ = resp.Body.Close()
		return nil
	}

	startOffset, expectedEnd, canResume := parseByteRangeResume(resp)
	validator := strings.TrimSpace(resp.Header.Get("ETag"))
	if validator == "" {
		validator = strings.TrimSpace(resp.Header.Get("Last-Modified"))
	}
	streamRemoteBody(streamCtx, cancelStream, w, resp.Body, remoteStreamResume{
		enabled:     canResume,
		nextOffset:  startOffset,
		expectedEnd: expectedEnd,
		validator:   validator,
		remoteURL:   remoteURL,
		proxyURL:    proxyURL,
		transports:  transports,
	})
	return nil
}

type remoteStreamResume struct {
	enabled     bool
	nextOffset  int64
	expectedEnd int64
	validator   string
	remoteURL   string
	proxyURL    string
	transports  *transportPool
}

type remoteStreamChunk struct {
	buf *[]byte
	n   int
}

func parseByteRangeResume(resp *http.Response) (start, expectedEnd int64, ok bool) {
	switch resp.StatusCode {
	case http.StatusPartialContent:
		return parseContentRangeBounds(resp.Header.Get("Content-Range"))
	case http.StatusOK:
		if resp.ContentLength > 0 && strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes") {
			return 0, resp.ContentLength, true
		}
		return 0, 0, false
	default:
		return 0, 0, false
	}
}

func parseContentRangeBounds(header string) (start, expectedEnd int64, ok bool) {
	trimmed := strings.TrimSpace(header)
	if len(trimmed) < len("bytes ") || !strings.EqualFold(trimmed[:len("bytes ")], "bytes ") {
		return 0, 0, false
	}
	rangePart, _, hasSlash := strings.Cut(strings.TrimSpace(trimmed[len("bytes "):]), "/")
	if !hasSlash {
		return 0, 0, false
	}
	startStr, endStr, hasDash := strings.Cut(rangePart, "-")
	if !hasDash {
		return 0, 0, false
	}
	s, err1 := strconv.ParseInt(startStr, 10, 64)
	e, err2 := strconv.ParseInt(endStr, 10, 64)
	if err1 != nil || err2 != nil || s < 0 || e < s {
		return 0, 0, false
	}
	return s, e + 1, true
}

func (r *remoteStreamResume) reopen(ctx context.Context) (io.ReadCloser, bool) {
	if !r.enabled || r.nextOffset >= r.expectedEnd {
		return nil, false
	}
	rangeHdr := fmt.Sprintf("bytes=%d-%d", r.nextOffset, r.expectedEnd-1)
	makeReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.remoteURL, nil)
		if err != nil {
			return nil, err
		}
		setRemoteAudioHeaders(req)
		req.Header.Set("Range", rangeHdr)
		if r.validator != "" {
			req.Header.Set("If-Range", r.validator)
		}
		return req, nil
	}
	resp, err := r.transports.doWithRetry(ctx, r.proxyURL, newRemoteAudioClient, makeReq)
	if err != nil {
		return nil, false
	}
	if resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		return nil, false
	}
	start, end, ok := parseContentRangeBounds(resp.Header.Get("Content-Range"))
	if !ok || start != r.nextOffset || end != r.expectedEnd {
		_ = resp.Body.Close()
		return nil, false
	}
	return resp.Body, true
}

func streamRemoteBody(
	ctx context.Context,
	cancel context.CancelFunc,
	w http.ResponseWriter,
	initialBody io.ReadCloser,
	resume remoteStreamResume,
) {
	chunks := make(chan remoteStreamChunk, remoteReadAheadChunks)

	go func() {
		defer close(chunks)
		body := initialBody
		defer func() {
			if body != nil {
				_ = body.Close()
			}
		}()

		resumeAttempts := 0
		for {
			bufPtr := remoteChunkPool.Get().(*[]byte)
			n, readErr := body.Read(*bufPtr)
			if n > 0 {
				resume.nextOffset += int64(n)
				select {
				case chunks <- remoteStreamChunk{buf: bufPtr, n: n}:
				case <-ctx.Done():
					remoteChunkPool.Put(bufPtr)
					return
				}
			} else {
				remoteChunkPool.Put(bufPtr)
			}

			if readErr == nil {
				continue
			}
			if readErr == io.EOF && (!resume.enabled || resume.nextOffset >= resume.expectedEnd) {
				return
			}
			if ctx.Err() != nil || !resume.enabled || resumeAttempts >= remoteMaxResumeAttempts {
				return
			}

			_ = body.Close()
			body = nil
			resumeAttempts++

			delay := remoteResumeBaseDelay * time.Duration(resumeAttempts)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			reopened, ok := resume.reopen(ctx)
			if !ok {
				return
			}
			body = reopened
		}
	}()

	rc := http.NewResponseController(w)
	var writeErr error
	for chunk := range chunks {
		if writeErr == nil {
			if _, err := w.Write((*chunk.buf)[:chunk.n]); err != nil {
				writeErr = err
				cancel()
			} else if len(chunks) == 0 {
				_ = rc.Flush()
			}
		}
		remoteChunkPool.Put(chunk.buf)
	}
}
