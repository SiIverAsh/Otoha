package asmr18

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

const (
	playbackEndpoint = BaseURL + "/wp-content/themes/ASMR18/api/play.php"
	maxPlayerField   = 1024
	numberedCDN      = `cdn[0-9]+\.cloudintech\.net`
)

var (
	legacyDirectory = regexp.MustCompile(`^https://` + numberedCDN + `/file/`)
	signedDirectory = regexp.MustCompile(`^https://(?:` + numberedCDN + `|hls\.asmr18\.fans)/s/[A-Za-z0-9_-]+/[0-9]+/(RJ(?:[0-9]{8}|[0-9]{6}))/`)
	playlistFile    = regexp.MustCompile(`^[A-Za-z0-9_+().~-]+\.m3u8$`)
)

// ValidMediaURL accepts legacy CDN playlists and signed HLS variants.
func ValidMediaURL(raw string) bool {
	return validMediaURL(raw, "")
}

func validMediaURL(raw, workno string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(u.Path, ".m3u8") || path.Clean(u.Path) != u.Path || strings.Contains(u.Path, `\`) {
		return false
	}
	if legacyDirectory.MatchString(raw) {
		return true
	}
	match := signedDirectory.FindStringSubmatch(raw)
	return match != nil && (workno == "" || match[1] == workno)
}

// The player encodes reversed ASCII with URL-safe Base64.
func playerField(value string) (string, bool) {
	if len(value) == 0 || len(value) > maxPlayerField || strings.ContainsAny(value, "\r\n") {
		return "", false
	}
	encoding := base64.RawURLEncoding
	if strings.HasSuffix(value, "=") {
		encoding = base64.URLEncoding
	}
	decoded, err := encoding.DecodeString(value)
	if err != nil {
		return "", false
	}
	slices.Reverse(decoded)
	return string(decoded), true
}

func playerLocations(tab *goquery.Selection, workno string) (locations []string, needsDirectory bool, err error) {
	for _, video := range tab.Find("video[data-hls][data-file]").EachIter() {
		number, ok := playerField(video.AttrOr("data-hls", ""))
		if !ok || number != workno {
			continue
		}
		file, ok := playerField(video.AttrOr("data-file", ""))
		if ok && playlistFile.MatchString(file) {
			locations = append(locations, file)
		}
	}
	// A tab can still contain obsolete scripts alongside the new player.
	if len(locations) > 0 {
		return locations, true, nil
	}
	body, err := tab.Html()
	if err != nil {
		return nil, false, fmt.Errorf("read ASMR18 player: %w", err)
	}
	for _, rawURL := range mediaURL.FindAllString(unpack(body), -1) {
		if validMediaURL(rawURL, workno) {
			locations = append(locations, rawURL)
		}
	}
	return locations, false, nil
}

func (c *Client) playbackDirectory(ctx context.Context, workno string) (string, error) {
	// Only the canonical page number selects the playback API request.
	body, err := c.get(ctx, playbackEndpoint+"?v="+workno)
	if err != nil {
		return "", fmt.Errorf("request ASMR18 playback directory: %w", err)
	}
	var response struct {
		Directory string `json:"u"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", errors.New("invalid ASMR18 playback response")
	}
	match := signedDirectory.FindStringSubmatch(response.Directory)
	if match == nil || match[0] != response.Directory || match[1] != workno {
		return "", errors.New("invalid ASMR18 playback directory")
	}
	return response.Directory, nil
}
