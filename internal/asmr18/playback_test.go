package asmr18

import (
	"encoding/base64"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	playerPage = BaseURL + "/allages/rj01784580/"
	playerAPI  = BaseURL + "/wp-content/themes/ASMR18/api/play.php?v=RJ01784580"
	playerBase = "https://hls.asmr18.fans/s/test_-token/1900000000/RJ01784580/"
	playerHTML = `<h1>Example</h1><video data-hls="MDg1NDg3MTBKUg" data-file="OHUzbS4wODU0ODcxMEpS"></video>`
)

func TestFetchSignedPlayersSharesDirectoryAndKeepsTabChapters(t *testing.T) {
	const page = `<h1>Multi</h1>
		<label for="file1">Original</label><div class="tab_content" id="file1_content">
			<video data-hls="MDg1NDg3MTBKUg" data-file="OHUzbS4wODU0ODcxMEpS"></video>
			<script>src="https://cdn3.cloudintech.net/file/RJ01784580/obsolete.m3u8"</script>
			<div id="chapter"><a data-value="0">Intro</a></div>
		</div>
		<label for="file2">Alt</label><div class="tab_content" id="file2_content">
			<video data-hls="MDg1NDg3MTBKUg" data-file="OHUzbS4wODU0ODcxMEpS"></video>
			<video data-hls="MDg1NDg3MTBKUg" data-file="OHUzbS5tZ2Irb24rMDg1NDg3MTBKUg"></video>
			<div id="chapter"><a data-value="10">Alt intro</a></div>
		</div>
		<div class="tab_content" id="file3_content">
			<script>src="https://cdn3.cloudintech.net/file/RJ01784580/legacy.m3u8"</script>
		</div>`
	var calls []string
	client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		switch r.URL.String() {
		case playerPage:
			return responseFor(r, http.StatusOK, page), nil
		case playerAPI:
			if r.Method != http.MethodGet || r.Referer() != BaseURL+"/" || r.Header.Get("Origin") != BaseURL {
				t.Errorf("unexpected playback request: %s %v", r.Method, r.Header)
			}
			return responseFor(r, http.StatusOK, `{"u":"`+playerBase+`"}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	}), 0)
	work, err := client.FetchWithOptions(t.Context(), playerPage, FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{playerPage, playerAPI}) {
		t.Fatalf("requests = %v", calls)
	}
	want := []Track{
		{Key: "file1_content-1", Title: "Original", URL: playerBase + "RJ01784580.m3u8", Chapters: []Chapter{{Title: "Intro"}}},
		{Key: "file2_content-1", Title: "Alt", URL: playerBase + "RJ01784580+no+bgm.m3u8", Chapters: []Chapter{{Title: "Alt intro", Start: 10}}},
		{Key: "file3_content-1", Title: "Multi", URL: "https://cdn3.cloudintech.net/file/RJ01784580/legacy.m3u8"},
	}
	if !reflect.DeepEqual(work.Tracks, want) {
		t.Fatalf("tracks = %+v, want %+v", work.Tracks, want)
	}
}

func TestSignedPlayerOnlyResolvesWhenFetchingTracks(t *testing.T) {
	const html = playerHTML + `<div id="post-tag"><a href="/cv/alice/">Alice</a></div>`
	client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != playerPage {
			t.Fatalf("credits triggered a playback request: %s", r.URL)
		}
		return responseFor(r, http.StatusOK, html), nil
	}), 0)
	credits, err := client.FetchCredits(t.Context(), playerPage)
	if err != nil || !slices.Equal(credits.VAs, []string{"Alice"}) {
		t.Fatalf("credits = %+v, error = %v", credits, err)
	}
	if _, err := Parse(playerPage, html); err == nil {
		t.Fatal("offline parser returned an unresolved playlist as playable")
	}
}

func TestFetchSignedPlayerProbesResolvedPlaylist(t *testing.T) {
	client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case playerPage:
			return responseFor(r, http.StatusOK, playerHTML), nil
		case playerAPI:
			return responseFor(r, http.StatusOK, `{"u":"`+playerBase+`"}`), nil
		case playerBase + "RJ01784580.m3u8":
			return responseFor(r, http.StatusOK, "#EXTM3U\n#EXTINF:12.5,\npart.ts\n#EXT-X-ENDLIST\n"), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	}), 0)
	work, err := client.Fetch(t.Context(), playerPage)
	if err != nil {
		t.Fatal(err)
	}
	if len(work.Tracks) != 1 || work.Tracks[0].Duration != 12.5 {
		t.Fatalf("unexpected tracks: %+v", work.Tracks)
	}
}

func TestInvalidPlayerFieldsNeverRequestPlayback(t *testing.T) {
	field := func(text string) string {
		value := []byte(text)
		slices.Reverse(value)
		return base64.RawURLEncoding.EncodeToString(value)
	}
	for _, invalid := range []string{
		strings.Replace(playerHTML, "MDg1NDg3MTBKUg", field("RJ01784581"), 1),
		strings.Replace(playerHTML, "MDg1NDg3MTBKUg", "!", 1),
		strings.Replace(playerHTML, "OHUzbS4wODU0ODcxMEpS", field("../a.m3u8"), 1),
		strings.Replace(playerHTML, "OHUzbS4wODU0ODcxMEpS", field("https://example.org/a.m3u8"), 1),
		strings.Replace(playerHTML, "OHUzbS4wODU0ODcxMEpS", field("a.mp3"), 1),
		strings.Replace(playerHTML, "OHUzbS4wODU0ODcxMEpS", field(strings.Repeat("x", 800)+".m3u8"), 1),
	} {
		client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != playerPage {
				t.Fatalf("unexpected request %s", r.URL)
			}
			return responseFor(r, http.StatusOK, invalid), nil
		}), 0)
		if _, err := client.FetchWithOptions(t.Context(), playerPage, FetchOptions{}); err == nil {
			t.Error("accepted invalid player")
		}
	}
}

func TestPlaybackDirectoryMustMatchWorkAndHost(t *testing.T) {
	bodies := []string{"invalid JSON", "[]", "{}", `{"u":null}`, `{"u":42}`}
	for _, directory := range []string{
		strings.Replace(playerBase, "https:", "http:", 1),
		strings.Replace(playerBase, "hls.", "user@hls.", 1),
		strings.Replace(playerBase, ".fans/", ".fans:443/", 1),
		strings.Replace(playerBase, ".fans/", ".fans.example.org/", 1),
		strings.Replace(playerBase, "hls.", "other.", 1),
		strings.Replace(playerBase, "/s/", "/file/", 1),
		strings.Replace(playerBase, "RJ01784580", "RJ01784581", 1),
		playerBase + "extra/", playerBase + "?q=", playerBase + "#fragment",
	} {
		bodies = append(bodies, `{"u":"`+directory+`"}`)
	}
	for _, body := range bodies {
		client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == playerPage {
				return responseFor(r, http.StatusOK, playerHTML), nil
			}
			return responseFor(r, http.StatusOK, body), nil
		}), 0)
		_, err := client.FetchWithOptions(t.Context(), playerPage, FetchOptions{})
		if err == nil || strings.Contains(err.Error(), "test_-token") {
			t.Errorf("response %q returned error %v", body, err)
		}
	}
}

func TestPlaybackRequestPreservesUpstreamError(t *testing.T) {
	client := NewWithTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == playerPage {
			return responseFor(r, http.StatusOK, playerHTML), nil
		}
		resp := responseFor(r, http.StatusTooManyRequests, "")
		resp.Header.Set("Retry-After", "12")
		return resp, nil
	}), 0)
	_, err := client.FetchWithOptions(t.Context(), playerPage, FetchOptions{})
	var upstream *HTTPError
	if !errors.As(err, &upstream) || upstream.StatusCode != http.StatusTooManyRequests || upstream.RetryAfter != "12" {
		t.Fatalf("lost upstream error: %v", err)
	}
}

func TestSignedPlaylistTransportErrorOmitsToken(t *testing.T) {
	failure := errors.New("connection interrupted")
	client := NewWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, failure
	}), 0)
	_, err := client.ProbeMediaDuration(t.Context(), playerBase+"audio.m3u8")
	if !errors.Is(err, failure) || strings.Contains(err.Error(), "test_-token") {
		t.Fatalf("unexpected playback error: %v", err)
	}
}

func TestValidMediaURLForSignedPlaylists(t *testing.T) {
	for _, base := range []string{playerBase, strings.Replace(playerBase, "hls.asmr18.fans", "cdn3.cloudintech.net", 1)} {
		if !ValidMediaURL(base + "audio/main.m3u8") {
			t.Errorf("rejected variant %q", base)
		}
		for _, path := range []string{"../other.m3u8", "sub/%2e%2e/other.m3u8", "main.ts"} {
			if ValidMediaURL(base + path) {
				t.Errorf("accepted %q", base+path)
			}
		}
	}
	for _, raw := range []string{
		"https://hls.asmr18.fans/file/RJ01784580/main.m3u8",
		"https://cdn3.cloudintech.net/file/../other.m3u8",
		"https://hls.asmr18.fans.evil.test/s/token/123/RJ01784580/main.m3u8",
		"https://hls.asmr18.fans/s/token/bad/RJ01784580/main.m3u8",
	} {
		if ValidMediaURL(raw) {
			t.Errorf("accepted %q", raw)
		}
	}
}
