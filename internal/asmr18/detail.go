package asmr18

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// FetchCredits reads a work's published credits without resolving media.
func (c *Client) FetchCredits(ctx context.Context, raw string) (*dlsite.Metadata, error) {
	canonical, err := PageURL(raw)
	if err != nil {
		return nil, err
	}
	body, err := c.get(ctx, canonical)
	if err != nil {
		return nil, err
	}
	location, err := url.Parse(canonical)
	if err != nil {
		return nil, err
	}
	return parseCredits(location, body)
}

func parseCredits(location *url.URL, body []byte) (*dlsite.Metadata, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, link := range doc.Find(`link[rel=canonical], meta[property="og:url"]`).EachIter() {
		address := link.AttrOr("href", link.AttrOr("content", ""))
		canonical, err := PageURL(strings.TrimSpace(address))
		if err != nil || canonical != location.String() {
			return nil, dlsite.ErrWorkNotFound
		}
	}
	title := strings.TrimSpace(doc.Find("h1").First().Text())
	tags := doc.Find("#post-tag")
	if title == "" || tags.Length() == 0 {
		return nil, errors.New("missing ASMR18 work credits")
	}
	credits := &dlsite.Metadata{
		Workno: dlsite.NormalizeWorkno(path.Base(location.Path)), Title: title, SourceURL: location.String(),
		Source: "asmr18", AgeCategory: dlsite.AgeR18,
	}
	if strings.HasPrefix(location.Path, "/allages/") {
		credits.AgeCategory = dlsite.AgeGeneral
	}
	groups := make(map[string][]string)
	for _, link := range tags.Find("a[href]").EachIter() {
		target, err := location.Parse(strings.TrimSpace(link.AttrOr("href", "")))
		if err != nil || target.Scheme != "https" || target.Host != location.Host || target.User != nil ||
			target.RawQuery != "" || target.Fragment != "" || target.ForceQuery {
			continue
		}
		parts := strings.Split(target.EscapedPath(), "/")
		if len(parts) != 4 || parts[3] != "" {
			continue
		}
		if _, err := decodeTaxonomySlug(parts[2]); err != nil {
			continue
		}
		kind := parts[1]
		name := strings.TrimSpace(facetCount.ReplaceAllString(link.Text(), ""))
		if name == "" || slices.Contains(groups[kind], name) {
			continue
		}
		groups[kind] = append(groups[kind], name)
		if kind == "series" && credits.SeriesID == "" {
			credits.SeriesID, credits.SeriesName = parts[2], name
		}
	}
	credits.VAs = groups["cv"]
	credits.CircleName = strings.Join(groups["circle"], " / ")
	credits.Scenarios = groups["scenario"]
	credits.Illusts = groups["illustrator"]
	credits.Musics = groups["music"]
	credits.Tags = groups["genre"]
	return credits, nil
}

// BrowseSeries loads the original, percent-encoded archive slug.
func (c *Client) BrowseSeries(ctx context.Context, slug string, page int) (CatalogPage, error) {
	if _, err := decodeTaxonomySlug(slug); err != nil {
		return CatalogPage{}, err
	}
	base, err := url.Parse(BaseURL + "/series/" + slug + "/")
	if err != nil {
		return CatalogPage{}, err
	}
	return c.readCatalog(ctx, base, "", page)
}
