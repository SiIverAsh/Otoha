package stream

import (
	"context"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

const (
	streamMaxIdleConns          = 64
	streamMaxIdleConnsPerHost   = 16
	streamIdleConnTimeout       = 90 * time.Second
	streamTLSHandshakeTimeout   = 10 * time.Second
	streamResponseHeaderTimeout = 15 * time.Second
	streamHTTP2PingInterval     = 15 * time.Second
	streamHTTP2PingTimeout      = 5 * time.Second
	maxCachedTransports         = 4
	streamClientMaxRetries      = 3
	streamPrefetchMaxRetries    = 1
	streamRetryBodyDrainLimit   = 64 * 1024
	streamMaxRetryAfterDelay    = 2 * time.Second
)

var (
	defaultTransports = newTransportPool(buildStreamingTransport)
	streamRetryDelays = [...]time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second}
)

type transportPool struct {
	mu      sync.RWMutex
	entries map[string]*http.Transport
	build   func(proxyURL string) (*http.Transport, error)
}

func newTransportPool(build func(proxyURL string) (*http.Transport, error)) *transportPool {
	return &transportPool{
		entries: make(map[string]*http.Transport),
		build:   build,
	}
}

func buildStreamingTransport(proxyURL string) (*http.Transport, error) {
	tr, err := dlsite.BuildHTTPTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	// Custom DialContext disables HTTP/2 unless ForceAttemptHTTP2 is enabled.
	// SendPingTimeout probes idle HTTP/2 sockets so NAT/VPN drops are evicted
	// before a media segment request stalls on a half-open connection.
	tr.ForceAttemptHTTP2 = true
	tr.MaxIdleConns = streamMaxIdleConns
	tr.MaxIdleConnsPerHost = streamMaxIdleConnsPerHost
	tr.IdleConnTimeout = streamIdleConnTimeout
	tr.TLSHandshakeTimeout = streamTLSHandshakeTimeout
	tr.ResponseHeaderTimeout = streamResponseHeaderTimeout
	tr.HTTP2 = &http.HTTP2Config{
		SendPingTimeout: streamHTTP2PingInterval,
		PingTimeout:     streamHTTP2PingTimeout,
	}
	return tr, nil
}

func transportCacheKey(proxyURL string) string {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed != "" {
		return "explicit:" + trimmed
	}
	return "auto:" + strings.Join([]string{
		os.Getenv("HTTP_PROXY"),
		os.Getenv("HTTPS_PROXY"),
		os.Getenv("NO_PROXY"),
		os.Getenv("http_proxy"),
		os.Getenv("https_proxy"),
		os.Getenv("no_proxy"),
	}, "\x00")
}

// PooledTransport returns a shared HTTP/2-capable transport configured for
// proxyURL so online catalog, detail, subtitle, and media requests reuse one
// connection pool instead of allocating a new transport per request.
func PooledTransport(proxyURL string) (*http.Transport, error) {
	_, tr, err := defaultTransports.get(proxyURL)
	return tr, err
}

func (p *transportPool) get(proxyURL string) (string, *http.Transport, error) {
	key := transportCacheKey(proxyURL)
	p.mu.RLock()
	tr := p.entries[key]
	p.mu.RUnlock()
	if tr != nil {
		return key, tr, nil
	}

	built, err := p.build(proxyURL)
	if err != nil {
		return "", nil, err
	}

	var evicted []*http.Transport
	p.mu.Lock()
	if existing := p.entries[key]; existing != nil {
		p.mu.Unlock()
		built.CloseIdleConnections()
		return key, existing, nil
	}
	if len(p.entries) >= maxCachedTransports {
		evicted = make([]*http.Transport, 0, len(p.entries))
		for k, old := range p.entries {
			evicted = append(evicted, old)
			delete(p.entries, k)
		}
	}
	p.entries[key] = built
	p.mu.Unlock()

	for _, old := range evicted {
		old.CloseIdleConnections()
	}
	return key, built, nil
}

func (p *transportPool) invalidate(key string, failed *http.Transport) {
	if failed == nil {
		return
	}
	p.mu.Lock()
	removed := p.entries[key] == failed
	if removed {
		delete(p.entries, key)
	}
	p.mu.Unlock()
	if removed {
		failed.CloseIdleConnections()
	}
}

func isRetryableUpstreamStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
		520, 521, 522, 523, 524:
		return true
	default:
		return false
	}
}

func retryDelay(attempt int, retryAfterHeader string) time.Duration {
	delay := streamRetryDelays[min(attempt, len(streamRetryDelays)-1)]
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfterHeader)); err == nil && secs > 0 {
		suggested := time.Duration(secs) * time.Second
		if suggested > streamMaxRetryAfterDelay {
			suggested = streamMaxRetryAfterDelay
		}
		if suggested > delay {
			delay = suggested
		}
	}
	return delay
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (p *transportPool) doWithRetry(
	ctx context.Context,
	proxyURL string,
	makeClient func(*http.Transport) *http.Client,
	makeReq func() (*http.Request, error),
) (*http.Response, error) {
	return p.doWithRetryLimit(ctx, proxyURL, streamClientMaxRetries, makeClient, makeReq)
}

func (p *transportPool) doWithRetryLimit(
	ctx context.Context,
	proxyURL string,
	maxRetries int,
	makeClient func(*http.Transport) *http.Client,
	makeReq func() (*http.Request, error),
) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		key, tr, err := p.get(proxyURL)
		if err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}
		req, err := makeReq()
		if err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}

		resp, err := makeClient(tr).Do(req)
		if err == nil {
			if !isRetryableUpstreamStatus(resp.StatusCode) || attempt == maxRetries || ctx.Err() != nil {
				return resp, nil
			}
			retryAfter := resp.Header.Get("Retry-After")
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, streamRetryBodyDrainLimit))
			_ = resp.Body.Close()
			if sleepErr := sleepWithContext(ctx, retryDelay(attempt, retryAfter)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}

		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		// Replace the pooled transport to recover from stale sockets or
		// macOS system proxy switches; retry immediately once, then back off.
		p.invalidate(key, tr)
		if attempt == maxRetries {
			return nil, err
		}
		if attempt > 0 {
			if sleepErr := sleepWithContext(ctx, retryDelay(attempt-1, "")); sleepErr != nil {
				return nil, lastErr
			}
		}
	}
	return nil, lastErr
}
