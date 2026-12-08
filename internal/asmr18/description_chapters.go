package asmr18

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/text/width"
)

const (
	descriptionBlocks = "#chapter, #post-info, #post-content, .post-content, .entry-content"
	clockPattern      = `[0-9０-９]{1,4}[:：](?:[0-5０-５][0-9０-９][:：])?[0-5０-５][0-9０-９]`
	wrappedClock      = `(?:\[` + clockPattern + `\]|【` + clockPattern + `】|\(` + clockPattern + `\)|（` + clockPattern + `）)`
	rowSeparator      = `(?:[\p{Zs}\t]*[|:：–—-][\p{Zs}\t]*|[\p{Zs}\t]+)`
)

var (
	chapterClock  = regexp.MustCompile(clockPattern)
	leadingClock  = regexp.MustCompile(`^(` + wrappedClock + rowSeparator + `?|` + clockPattern + rowSeparator + `)(.+)$`)
	trailingClock = regexp.MustCompile(`^(.+?)(` + rowSeparator + `?` + wrappedClock + `|` + rowSeparator + clockPattern + `)$`)
)

func chapterContent(scope *goquery.Selection) *goquery.Selection {
	content := scope.Clone()
	content.Find(".tab_content, #comments, .comments-area, script, style").Remove()
	return content
}

func linkedChapters(content *goquery.Selection) []Chapter {
	var chapters []Chapter
	for _, anchor := range content.Find("#chapter a[data-value]").EachIter() {
		start, err := strconv.ParseFloat(anchor.AttrOr("data-value", ""), 64)
		if err != nil || start < 0 || math.IsNaN(start) || math.IsInf(start, 0) {
			continue
		}
		anchor.Find("span").Remove()
		chapters = append(chapters, Chapter{Title: strings.TrimSpace(anchor.Text()), Start: start})
	}
	return chapters
}

func descriptionChapters(content *goquery.Selection) []Chapter {
	var chapters []Chapter
	blocks := content.Find(descriptionBlocks)
	if blocks.Length() == 0 && content.Is(".tab_content") {
		blocks = content
	}
	for _, block := range blocks.Nodes {
		var body strings.Builder
		writeDescriptionText(&body, block)
		candidate := parseChapterRows(body.String())
		if len(candidate) == 0 {
			continue
		}
		if chapters != nil && !slices.Equal(chapters, candidate) {
			return nil
		}
		chapters = candidate
	}
	return chapters
}

func writeDescriptionText(body *strings.Builder, node *html.Node) {
	if node.Type == html.TextNode {
		body.WriteString(node.Data)
		return
	}
	separator := ""
	switch node.DataAtom {
	case atom.Br, atom.Div, atom.P, atom.Li, atom.Tr, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		separator = "\n"
	case atom.Td, atom.Th:
		separator = " "
	}
	body.WriteString(separator)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		writeDescriptionText(body, child)
	}
	body.WriteString(separator)
}

func parseChapterRows(body string) []Chapter {
	var chapters []Chapter
	for line := range strings.SplitSeq(body, "\n") {
		chapter, ok := parseDescriptionRow(strings.TrimSpace(line))
		if !ok {
			continue
		}
		// Rows with multiple times can describe ranges or different editions.
		if chapter.Title == "" || chapterClock.MatchString(chapter.Title) {
			return nil
		}
		// A zero start and strictly increasing offsets distinguish cues from durations.
		if len(chapters) == 0 && chapter.Start != 0 ||
			len(chapters) > 0 && chapter.Start <= chapters[len(chapters)-1].Start {
			return nil
		}
		chapters = append(chapters, chapter)
	}
	if len(chapters) < 2 {
		return nil
	}
	return chapters
}

func parseDescriptionRow(line string) (Chapter, bool) {
	var timestamp, title string
	if match := leadingClock.FindStringSubmatch(line); match != nil {
		timestamp, title = match[1], match[2]
	} else if match := trailingClock.FindStringSubmatch(line); match != nil {
		title, timestamp = match[1], match[2]
	} else {
		return Chapter{}, false
	}
	title = strings.TrimSpace(strings.Trim(strings.TrimSpace(title), "-–—|:："))
	clock := width.Fold.String(chapterClock.FindString(timestamp))
	var seconds int
	for part := range strings.SplitSeq(clock, ":") {
		value, _ := strconv.Atoi(part) // The clock pattern accepts only bounded digits.
		seconds = seconds*60 + value
	}
	return Chapter{Title: title, Start: float64(seconds)}, true
}
