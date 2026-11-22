package dlsite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/text/width"
)

const (
	trackListSelector  = "ul.c-productContent__trackList"
	trackItemSelector  = "li.c-productContent__trackListItem"
	trackTitleSelector = ".c-productContent__trackItemTitle"
	trackTimeSelector  = ".c-productContent__trackItemTime"
	trackTimeFormat    = `[0-9０-９]{1,4}[:：](?:[0-5０-５][0-9０-９][:：])?[0-5０-５][0-9０-９]`
	trackNumberFormat  = `[0-9０-９]{1,3}`
	trackNamePrefix    = `(?:トラック|(?i:track))[ \t　]*`
)

var (
	trackDurationPattern    = regexp.MustCompile(`^` + trackTimeFormat + `$`)
	trackTextTimePattern    = regexp.MustCompile(`(?:[(（](?:SE(?:あり|なし)[/／])?` + trackTimeFormat + `[)）]|` + trackTimeFormat + `)$`)
	trackOtherTimePattern   = regexp.MustCompile(trackTimeFormat)
	trackApproximatePattern = regexp.MustCompile(`(?i)(?:約|およそ|\babout|\bapprox(?:\.|imately)?)$`)
	trackTextRowPatterns    = [...]*regexp.Regexp{
		regexp.MustCompile(`^(` + trackNumberFormat + `)[ .．、_　\t]*([^0-9０-９].*|)$`),
		regexp.MustCompile(`^【[ \t　]*` + trackNamePrefix + `(` + trackNumberFormat + `)[ \t　]*】(.*)$`),
		regexp.MustCompile(`^(?:★[ \t　]*)?` + trackNamePrefix + `(` + trackNumberFormat + `)[ .．、_　\t:：-]*([^0-9０-９].*|)$`),
	}
)

// TrackListEntry is a track name and whole-second duration published on DLsite.
type TrackListEntry struct {
	Title           string
	DurationSeconds float64
}

// FetchTrackList reads the public work page for a complete timed track list
// in its track table or a numbered description. It returns an empty list
// when the page lacks an unambiguous timed list.
func (c *Client) FetchTrackList(ctx context.Context, workno string) ([]TrackListEntry, error) {
	workno = NormalizeWorkno(workno)
	if workno == "" {
		return nil, errors.New("fetch DLsite track list requires a valid RJ number")
	}
	body, err := c.getBytesWithStatusRetry(ctx, c.workHTMLURL(workno), FormatLocaleCookie("ja_jp"), func(status int) bool {
		return isTransientHTTPStatus(status) && !isTrackListAccessStatus(status)
	})
	if err != nil {
		return nil, err
	}
	return parseTrackListHTML(body)
}

// IsTrackListAccessError reports whether DLsite restricted the requests.
func IsTrackListAccessError(err error) bool {
	var response *httpStatusError
	return errors.As(err, &response) && isTrackListAccessStatus(response.StatusCode)
}

func isTrackListAccessStatus(status int) bool {
	switch status {
	case http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return true
	default:
		return false
	}
}

func parseTrackListHTML(body []byte) ([]TrackListEntry, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse DLsite work page for track list: %w", err)
	}

	var tracks []TrackListEntry
	for _, list := range doc.Find(trackListSelector).EachIter() {
		entries := parseTrackList(list)
		if len(entries) < 2 {
			continue
		}
		if tracks != nil {
			return nil, nil
		}
		tracks = entries
	}
	if tracks != nil {
		return tracks, nil
	}
	for _, description := range doc.Find(".c-productContent__text").Nodes {
		entries := parseNumberedTrackList(description)
		if len(entries) < 2 {
			continue
		}
		if tracks != nil {
			return nil, nil
		}
		tracks = entries
	}
	return tracks, nil
}

func parseTrackList(list *goquery.Selection) []TrackListEntry {
	items := list.ChildrenFiltered(trackItemSelector)
	var entries []TrackListEntry
	for index, item := range items.EachIter() {
		title := strings.TrimSpace(item.Find(trackTitleSelector).Text())
		if isTrackListTotal(title) && index == items.Length()-1 {
			continue
		}
		duration := parseTrackDuration(strings.TrimSpace(item.Find(trackTimeSelector).Text()))
		if title == "" || duration == 0 {
			return nil
		}
		entries = append(entries, TrackListEntry{Title: title, DurationSeconds: duration})
	}
	return entries
}

func parseNumberedTrackList(description *html.Node) []TrackListEntry {
	var text strings.Builder
	writeTrackListText(&text, description)

	var entries []TrackListEntry
	firstNumber := 0
	for line := range strings.SplitSeq(text.String(), "\n") {
		row := matchNumberedTrackLine(strings.TrimSpace(line))
		if row == nil {
			continue
		}
		number, _ := strconv.Atoi(width.Fold.String(row[1]))
		if len(entries) == 0 {
			if number > 1 {
				return nil
			}
			firstNumber = number
		}
		if number != firstNumber+len(entries) {
			return nil
		}
		entry, ok := parseNumberedTrack(row[2])
		if !ok {
			return nil
		}
		entries = append(entries, entry)
	}
	return entries
}

func matchNumberedTrackLine(line string) []string {
	for _, pattern := range trackTextRowPatterns {
		if row := pattern.FindStringSubmatch(line); row != nil {
			return row
		}
	}
	return nil
}

func writeTrackListText(text *strings.Builder, node *html.Node) {
	if node.Type == html.TextNode {
		text.WriteString(node.Data)
	} else if node.DataAtom == atom.Br {
		text.WriteByte('\n')
	}
	for child := range node.ChildNodes() {
		writeTrackListText(text, child)
	}
}

func parseNumberedTrack(label string) (TrackListEntry, bool) {
	match := trackTextTimePattern.FindStringIndex(label)
	if match == nil {
		return TrackListEntry{}, false
	}
	title := strings.TrimRight(strings.TrimSpace(label[:match[0]]), "・…")
	title = strings.TrimSpace(title)
	if title == "" || strings.TrimRight(title, "~～〜-–－:：") != title {
		return TrackListEntry{}, false
	}
	if trackApproximatePattern.MatchString(title) {
		return TrackListEntry{}, false
	}
	if trackOtherTimePattern.MatchString(title) {
		return TrackListEntry{}, false
	}
	durationLabel := strings.Trim(label[match[0]:], "()（）")
	if annotationEnd := strings.IndexAny(durationLabel, "/／"); annotationEnd >= 0 {
		durationLabel = strings.TrimLeft(durationLabel[annotationEnd:], "/／")
	}
	seconds := parseTrackDuration(durationLabel)
	return TrackListEntry{Title: title, DurationSeconds: seconds}, seconds > 0
}

func isTrackListTotal(title string) bool {
	switch strings.TrimRight(title, ":：") {
	case "総収録時間", "合計収録時間", "合計時間", "総再生時間", "合計":
		return true
	default:
		return false
	}
}

func parseTrackDuration(label string) float64 {
	label = width.Fold.String(label)
	if strings.HasPrefix(label, "(") && strings.HasSuffix(label, ")") {
		label = strings.TrimSpace(label[1 : len(label)-1])
	}
	if !trackDurationPattern.MatchString(label) {
		return 0
	}
	seconds := 0
	for component := range strings.SplitSeq(label, ":") {
		// The pattern limits components to at most four digits.
		value, _ := strconv.Atoi(component)
		seconds = seconds*60 + value
	}
	return float64(seconds)
}
