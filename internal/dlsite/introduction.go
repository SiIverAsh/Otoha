package dlsite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

var introductionPath = regexp.MustCompile(`(?i)^/[^/]+/(?:work|announce)/=/product_id/([RBV]J[0-9]+)(?:\.html)?/?$`)

// IntroductionBlock is an ordered paragraph, heading or DLsite image.
// No HTML or scripts from the product page are forwarded to the browser.
type IntroductionBlock struct {
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	URL      string `json:"url,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

// FetchIntroduction loads a Japanese product description or announcement.
func (c *Client) FetchIntroduction(ctx context.Context, workno, section string, preview bool) ([]IntroductionBlock, error) {
	workno = NormalizeWorkno(workno)
	if workno == "" || !ValidStorefront(section) {
		return nil, errors.New("invalid DLsite product or storefront")
	}
	kind := "work"
	if preview {
		kind = "announce"
	}
	address := fmt.Sprintf("%s/%s/%s/=/product_id/%s.html", c.opts.BaseURL, section, kind, workno)
	body, err := c.getBytes(ctx, address, FormatLocaleCookie("ja_jp"))
	if err != nil {
		return nil, err
	}
	return parseIntroduction(body, workno)
}

func parseIntroduction(body []byte, workno string) ([]IntroductionBlock, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse DLsite introduction: %w", err)
	}
	if !matchesProduct(doc, workno) {
		return nil, ErrWorkNotFound
	}
	sections := doc.Find(".c-productContent, .work_parts_container")
	if sections.Length() == 0 {
		sections = doc.Find(".c-productContent__text, .work_parts_area")
	}
	blocks := []IntroductionBlock{}
	for _, section := range sections.EachIter() {
		reader := introductionReader{}
		reader.visit(section.Get(0))
		reader.flush()
		if slices.ContainsFunc(reader.blocks, func(b IntroductionBlock) bool { return b.Kind != "heading" }) {
			blocks = append(blocks, reader.blocks...)
		}
	}
	return blocks, nil
}

// Translation pages often reuse artwork from the original. Check only
// product identifiers, rejecting redirects and contradictory editions.
func matchesProduct(doc *goquery.Document, workno string) bool {
	links := doc.Find(`link[rel=canonical], meta[property="og:url"]`)
	for _, link := range links.EachIter() {
		raw := link.AttrOr("href", link.AttrOr("content", ""))
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") ||
			(!strings.EqualFold(u.Hostname(), "www.dlsite.com") && !strings.EqualFold(u.Hostname(), "dlsite.com")) {
			return false
		}
		match := introductionPath.FindStringSubmatch(u.EscapedPath())
		if match == nil || !strings.EqualFold(match[1], workno) {
			return false
		}
	}
	verified := links.Length() > 0
	for _, script := range doc.Find(`script[type="application/ld+json"]`).EachIter() {
		body := []byte(strings.TrimSpace(script.Text()))
		if !json.Valid(body) {
			return false
		}
		if body[0] != '{' {
			continue
		}
		var record struct {
			Type string `json:"@type"`
			SKU  string `json:"sku"`
		}
		if err := json.Unmarshal(body, &record); err != nil {
			return false
		}
		if record.Type == "Product" && record.SKU != "" {
			if !strings.EqualFold(record.SKU, workno) {
				return false
			}
			verified = true
		}
	}
	return verified
}

func introductionImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "img.dlsite.jp") ||
		u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	return u.String()
}

func webpSource(node *goquery.Selection) string {
	mime := strings.TrimSpace(node.AttrOr("type", ""))
	if mime != "" && !strings.EqualFold(mime, "image/webp") {
		return ""
	}
	for _, attribute := range []string{"data-srcset", "srcset"} {
		for candidate := range strings.SplitSeq(node.AttrOr(attribute, ""), ",") {
			fields := strings.Fields(candidate)
			if len(fields) == 0 {
				continue
			}
			address := introductionImageURL(fields[0])
			path, _, _ := strings.Cut(address, "?")
			if address != "" && (mime != "" || strings.HasSuffix(strings.ToLower(path), ".webp")) {
				return address
			}
		}
	}
	return ""
}

func introductionImage(img *goquery.Selection) IntroductionBlock {
	original := cmp.Or(introductionImageURL(img.AttrOr("data-src", "")), introductionImageURL(img.AttrOr("src", "")))
	var preferred string
	if img.Parent().Is("picture") {
		for _, source := range img.PrevAllFiltered("source").EachIter() {
			if preferred = webpSource(source); preferred != "" {
				break
			}
		}
	}
	preferred = cmp.Or(preferred, webpSource(img), original)
	if preferred == original {
		original = ""
	}
	return IntroductionBlock{Kind: "image", Text: strings.TrimSpace(img.AttrOr("alt", "")), URL: preferred, Fallback: original}
}

type introductionReader struct {
	blocks []IntroductionBlock
	text   strings.Builder
}

func (r *introductionReader) flush() {
	lines := strings.Split(r.text.String(), "\n")
	r.text.Reset()
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	if text := strings.TrimSpace(strings.Join(lines, "\n")); text != "" {
		r.blocks = append(r.blocks, IntroductionBlock{Kind: "paragraph", Text: text})
	}
}

func (r *introductionReader) visit(node *html.Node) {
	if node.Type == html.TextNode {
		r.text.WriteString(strings.ReplaceAll(node.Data, "\n", " "))
		return
	}
	if node.Type != html.ElementNode {
		return
	}
	element := goquery.NewDocumentFromNode(node).Selection
	switch node.Data {
	case "script", "style", "noscript", "template", "iframe", "svg", "button":
		return
	case "br":
		r.text.WriteByte('\n')
		return
	case "img":
		if image := introductionImage(element); image.URL != "" {
			r.flush()
			r.blocks = append(r.blocks, image)
		}
		return
	}
	if element.HasClass("c-productContent__trackList") {
		return
	}
	if element.HasClass("work_parts_heading") || slices.Contains([]string{"h2", "h3", "h4", "h5", "h6"}, node.Data) {
		r.flush()
		if title := strings.TrimSpace(element.Text()); title != "" {
			r.blocks = append(r.blocks, IntroductionBlock{Kind: "heading", Text: title})
		}
		return
	}
	switch node.Data {
	case "p", "div", "section", "blockquote", "ul", "ol", "li", "table", "tr", "td", "article", "figure", "figcaption", "dl", "dt", "dd", "hr":
		r.flush()
		defer r.flush()
	}
	for child := range node.ChildNodes() {
		r.visit(child)
	}
}
