package stream

import (
	"container/list"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	hlsCacheMaxBytes       = 32 << 20 // 32 MiB total in-memory HLS segment cache
	hlsCacheMaxEntryBytes  = 8 << 20  // skip caching single resources larger than 8 MiB
	hlsCacheEntryTTL       = 5 * time.Minute
	hlsCacheMaxPlaylists   = 32
	hlsPrefetchAhead       = 2
	hlsMaxGlobalPrefetches = 4
	hlsPrefetchTimeout     = 20 * time.Second
	hlsCopyChunkSize       = 64 * 1024
)

var defaultHLSCache = newHLSCache(defaultTransports)

type hlsPlaylistIndex struct {
	manifest string
	segments []string
	index    map[string]int
}

type hlsCachedEntry struct {
	key          string
	contentType  string
	acceptRanges string
	body         []byte
	expiresAt    time.Time
}

type hlsInflight struct {
	key         string
	manifest    string
	targetURL   string
	cancelFetch context.CancelFunc

	mu            sync.Mutex
	cond          *sync.Cond
	headersReady  bool
	status        int
	contentType   string
	acceptRanges  string
	contentLength int64
	buf           []byte
	done          bool
	err           error
	tooLarge      bool
	readers       int
}

func newHLSInflight(key, manifest, targetURL string, cancel context.CancelFunc) *hlsInflight {
	seg := &hlsInflight{
		key:           key,
		manifest:      manifest,
		targetURL:     targetURL,
		cancelFetch:   cancel,
		contentLength: -1,
	}
	seg.cond = sync.NewCond(&seg.mu)
	return seg
}

type hlsCache struct {
	mu            sync.Mutex
	entries       map[string]*list.Element
	entryOrder    *list.List
	totalBytes    int64
	maxBytes      int64
	maxEntryBytes int64
	entryTTL      time.Duration
	inflight      map[string]*hlsInflight
	playlists     map[string]*list.Element
	playlistOrder *list.List
	prefetchSem   chan struct{}
	transports    *transportPool
	now           func() time.Time
}

func newHLSCache(transports *transportPool) *hlsCache {
	return &hlsCache{
		entries:       make(map[string]*list.Element),
		entryOrder:    list.New(),
		maxBytes:      hlsCacheMaxBytes,
		maxEntryBytes: hlsCacheMaxEntryBytes,
		entryTTL:      hlsCacheEntryTTL,
		inflight:      make(map[string]*hlsInflight),
		playlists:     make(map[string]*list.Element),
		playlistOrder: list.New(),
		prefetchSem:   make(chan struct{}, hlsMaxGlobalPrefetches),
		transports:    transports,
		now:           time.Now,
	}
}

func hlsCacheKey(proxyURL, manifest, targetURL string) string {
	return transportCacheKey(proxyURL) + "\x00" + manifest + "\x00" + targetURL
}

func (c *hlsCache) recordPlaylist(manifest string, segments []string) {
	if len(segments) == 0 {
		return
	}
	copied := append([]string(nil), segments...)
	idx := make(map[string]int, len(copied))
	for i, segURL := range copied {
		if _, exists := idx[segURL]; !exists {
			idx[segURL] = i
		}
	}
	pl := &hlsPlaylistIndex{
		manifest: manifest,
		segments: copied,
		index:    idx,
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.playlists[manifest]; ok {
		elem.Value = pl
		c.playlistOrder.MoveToFront(elem)
		return
	}
	elem := c.playlistOrder.PushFront(pl)
	c.playlists[manifest] = elem
	for c.playlistOrder.Len() > hlsCacheMaxPlaylists {
		oldest := c.playlistOrder.Back()
		if oldest == nil {
			break
		}
		c.playlistOrder.Remove(oldest)
		delete(c.playlists, oldest.Value.(*hlsPlaylistIndex).manifest)
	}
}

func (c *hlsCache) lookup(key string) (*hlsCachedEntry, *hlsInflight) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*hlsCachedEntry)
		if !now.After(entry.expiresAt) {
			c.entryOrder.MoveToFront(elem)
			return entry, nil
		}
		c.removeEntryLocked(elem)
	}
	if seg, ok := c.inflight[key]; ok {
		seg.mu.Lock()
		seg.readers++
		seg.mu.Unlock()
		return nil, seg
	}
	return nil, nil
}

func (c *hlsCache) detachReader(seg *hlsInflight) {
	seg.mu.Lock()
	seg.readers--
	seg.mu.Unlock()
}

func (c *hlsCache) put(entry *hlsCachedEntry) {
	if entry == nil || int64(len(entry.body)) > c.maxEntryBytes {
		return
	}
	c.mu.Lock()
	c.putLocked(entry)
	c.mu.Unlock()
}

func (c *hlsCache) putLocked(entry *hlsCachedEntry) {
	if entry == nil || int64(len(entry.body)) > c.maxEntryBytes {
		return
	}
	if existing, ok := c.entries[entry.key]; ok {
		c.removeEntryLocked(existing)
	}
	size := int64(len(entry.body))
	for c.totalBytes+size > c.maxBytes {
		oldest := c.entryOrder.Back()
		if oldest == nil {
			break
		}
		c.removeEntryLocked(oldest)
	}
	if size > c.maxBytes {
		return
	}
	elem := c.entryOrder.PushFront(entry)
	c.entries[entry.key] = elem
	c.totalBytes += size
}

func (c *hlsCache) removeEntryLocked(elem *list.Element) {
	entry := elem.Value.(*hlsCachedEntry)
	c.entryOrder.Remove(elem)
	delete(c.entries, entry.key)
	c.totalBytes -= int64(len(entry.body))
}

type pendingPrefetch struct {
	ctx context.Context
	seg *hlsInflight
}

func (c *hlsCache) schedulePrefetch(manifest, currentURL, proxyURL string) {
	now := c.now()
	var toCancel []context.CancelFunc
	var toStart []pendingPrefetch

	c.mu.Lock()
	elem, ok := c.playlists[manifest]
	if !ok {
		c.mu.Unlock()
		return
	}
	c.playlistOrder.MoveToFront(elem)
	pl := elem.Value.(*hlsPlaylistIndex)
	currentIdx, found := pl.index[currentURL]
	if !found {
		c.mu.Unlock()
		return
	}

	keep := make(map[string]struct{}, hlsPrefetchAhead+1)
	keep[currentURL] = struct{}{}
	nextURLs := make([]string, 0, hlsPrefetchAhead)
	for offset := 1; offset <= hlsPrefetchAhead && currentIdx+offset < len(pl.segments); offset++ {
		nextURL := pl.segments[currentIdx+offset]
		if _, dup := keep[nextURL]; dup {
			continue
		}
		keep[nextURL] = struct{}{}
		nextURLs = append(nextURLs, nextURL)
	}

	// Abort superseded background prefetches for this manifest when no client is attached.
	for key, seg := range c.inflight {
		if seg.manifest != manifest {
			continue
		}
		if _, stillWanted := keep[seg.targetURL]; stillWanted {
			continue
		}
		seg.mu.Lock()
		idle := seg.readers == 0
		seg.mu.Unlock()
		if idle {
			delete(c.inflight, key)
			toCancel = append(toCancel, seg.cancelFetch)
		}
	}

	for _, nextURL := range nextURLs {
		key := hlsCacheKey(proxyURL, manifest, nextURL)
		if cached, exists := c.entries[key]; exists {
			entry := cached.Value.(*hlsCachedEntry)
			if !now.After(entry.expiresAt) {
				continue
			}
			c.removeEntryLocked(cached)
		}
		if _, active := c.inflight[key]; active {
			continue
		}
		select {
		case c.prefetchSem <- struct{}{}:
		default:
			goto doneScheduling
		}
		ctx, cancel := context.WithTimeout(context.Background(), hlsPrefetchTimeout)
		seg := newHLSInflight(key, manifest, nextURL, cancel)
		c.inflight[key] = seg
		toStart = append(toStart, pendingPrefetch{ctx: ctx, seg: seg})
	}

doneScheduling:
	c.mu.Unlock()

	for _, cancel := range toCancel {
		cancel()
	}
	for _, job := range toStart {
		go c.runPrefetch(job.ctx, job.seg, manifest, proxyURL)
	}
}

func (c *hlsCache) runPrefetch(ctx context.Context, seg *hlsInflight, manifest, proxyURL string) {
	defer func() { <-c.prefetchSem }()
	defer seg.cancelFetch()

	finish := func(entry *hlsCachedEntry, fetchErr error, tooLarge bool) {
		c.mu.Lock()
		if entry != nil {
			c.putLocked(entry)
		}
		if c.inflight[seg.key] == seg {
			delete(c.inflight, seg.key)
		}
		c.mu.Unlock()

		seg.mu.Lock()
		seg.done = true
		seg.err = fetchErr
		seg.tooLarge = tooLarge
		seg.cond.Broadcast()
		seg.mu.Unlock()
	}

	makeReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, seg.targetURL, nil)
		if err != nil {
			return nil, err
		}
		setHLSHeaders(req, false)
		return req, nil
	}
	resp, err := c.transports.doWithRetryLimit(ctx, proxyURL, streamPrefetchMaxRetries, newHLSSegmentClient(manifest), makeReq)
	if err != nil {
		finish(nil, err, false)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		finish(nil, fmt.Errorf("HLS HTTP %d", resp.StatusCode), false)
		return
	}
	if resp.ContentLength > c.maxEntryBytes {
		finish(nil, nil, true)
		return
	}

	seg.mu.Lock()
	seg.status = http.StatusOK
	seg.contentType = resp.Header.Get("Content-Type")
	seg.acceptRanges = resp.Header.Get("Accept-Ranges")
	seg.contentLength = resp.ContentLength
	if resp.ContentLength > 0 {
		seg.buf = make([]byte, 0, resp.ContentLength)
	}
	seg.headersReady = true
	seg.cond.Broadcast()
	seg.mu.Unlock()

	scratch := make([]byte, hlsCopyChunkSize)
	exceededCacheCap := false
	for {
		n, readErr := resp.Body.Read(scratch)
		if n > 0 {
			seg.mu.Lock()
			if int64(len(seg.buf)+n) > c.maxEntryBytes {
				if seg.readers == 0 {
					seg.mu.Unlock()
					finish(nil, nil, true)
					return
				}
				exceededCacheCap = true
				if int64(len(seg.buf)+n) > c.maxEntryBytes*2 {
					seg.mu.Unlock()
					finish(nil, fmt.Errorf("HLS resource exceeds stream buffer limit"), true)
					return
				}
			}
			seg.buf = append(seg.buf, scratch[:n]...)
			seg.cond.Broadcast()
			seg.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			finish(nil, readErr, false)
			return
		}
	}

	seg.mu.Lock()
	body := seg.buf
	expectedLen := seg.contentLength
	contentType := seg.contentType
	acceptRanges := seg.acceptRanges
	seg.mu.Unlock()

	if expectedLen >= 0 && int64(len(body)) != expectedLen {
		finish(nil, io.ErrUnexpectedEOF, false)
		return
	}
	if exceededCacheCap {
		finish(nil, nil, false)
		return
	}
	finish(&hlsCachedEntry{
		key:          seg.key,
		contentType:  contentType,
		acceptRanges: acceptRanges,
		body:         body,
		expiresAt:    c.now().Add(c.entryTTL),
	}, nil, false)
}

func (c *hlsCache) cancelAllPrefetches() {
	c.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(c.inflight))
	for _, seg := range c.inflight {
		cancels = append(cancels, seg.cancelFetch)
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func writeCachedHLSEntry(w http.ResponseWriter, entry *hlsCachedEntry) error {
	if entry.contentType != "" {
		w.Header().Set("Content-Type", entry.contentType)
	}
	if entry.acceptRanges != "" {
		w.Header().Set("Accept-Ranges", entry.acceptRanges)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(entry.body)))
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(entry.body)
	return err
}

func serveInflightHLS(ctx context.Context, w http.ResponseWriter, seg *hlsInflight) (bool, error) {
	stopWake := context.AfterFunc(ctx, func() {
		seg.mu.Lock()
		seg.cond.Broadcast()
		seg.mu.Unlock()
	})
	defer stopWake()

	seg.mu.Lock()
	for !seg.headersReady && !seg.done && ctx.Err() == nil {
		seg.cond.Wait()
	}
	if ctx.Err() != nil {
		seg.mu.Unlock()
		return true, ctx.Err()
	}
	if !seg.headersReady || seg.tooLarge || seg.status != http.StatusOK {
		seg.mu.Unlock()
		return false, nil
	}
	contentType := seg.contentType
	acceptRanges := seg.acceptRanges
	contentLength := seg.contentLength
	seg.mu.Unlock()

	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if acceptRanges != "" {
		w.Header().Set("Accept-Ranges", acceptRanges)
	}
	if contentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
	}
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	scratch := make([]byte, hlsCopyChunkSize)
	offset := 0
	for {
		seg.mu.Lock()
		for offset == len(seg.buf) && !seg.done && ctx.Err() == nil {
			seg.cond.Wait()
		}
		if ctx.Err() != nil {
			seg.mu.Unlock()
			return true, ctx.Err()
		}
		avail := len(seg.buf)
		done := seg.done
		fetchErr := seg.err
		n := 0
		if avail > offset {
			n = copy(scratch, seg.buf[offset:avail])
			offset += n
		}
		caughtUp := offset == avail
		seg.mu.Unlock()

		if n > 0 {
			if _, err := w.Write(scratch[:n]); err != nil {
				return true, err
			}
			if caughtUp && !done {
				_ = rc.Flush()
			}
		}
		if done && caughtUp {
			return true, fetchErr
		}
	}
}
