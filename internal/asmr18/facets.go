package asmr18

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/PuerkitoBio/goquery"
)

// FacetOption identifies an ASMR18 taxonomy archive and its display data.
type FacetOption struct {
	Value string
	Label string
	Count int
}

// CatalogFilters holds the category, keyword, and taxonomy values for a source search.
type CatalogFilters struct {
	Category  string
	Circle    string
	VA        string
	Tag       string
	Keyword   string
	ExtraTags []string
}

var (
	taxonomySlug = regexp.MustCompile(`\A[A-Za-z0-9._~!$&'()*+,;=:@%\-]+\z`)
	facetCount   = regexp.MustCompile(`\s*\(([\d,]+)\)\s*\z`)
)

func taxonomy(kind string) (string, error) {
	switch kind {
	case "circle":
		return "circle", nil
	case "va":
		return "cv", nil
	case "tag":
		return "genre", nil
	case "series":
		return "series", nil
	default:
		return "", fmt.Errorf("invalid ASMR18 facet kind")
	}
}

func decodeTaxonomySlug(value string) (string, error) {
	if !taxonomySlug.MatchString(value) {
		return "", fmt.Errorf("invalid ASMR18 facet slug")
	}
	decoded, err := url.PathUnescape(value)
	if err != nil || strings.TrimSpace(decoded) == "" || decoded == "." || decoded == ".." ||
		strings.ContainsAny(decoded, "/\\%") || strings.ContainsFunc(decoded, unicode.IsControl) {
		return "", fmt.Errorf("invalid ASMR18 facet slug")
	}
	return decoded, nil
}

// FetchFacetOptions reads the public taxonomy index for this kind.
func (c *Client) FetchFacetOptions(ctx context.Context, kind string) ([]FacetOption, error) {
	section, err := taxonomy(kind)
	if err != nil {
		return nil, err
	}
	location, err := url.Parse(BaseURL + "/" + section + "/")
	if err != nil {
		return nil, err
	}
	body, err := c.get(ctx, location.String())
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	var options []FacetOption
	seen := make(map[string]bool)
	doc.Find("#main a[href]").Each(func(_ int, anchor *goquery.Selection) {
		href, _ := anchor.Attr("href")
		target, err := location.Parse(strings.TrimSpace(href))
		if err != nil || target.Scheme != location.Scheme || target.Host != location.Host || target.User != nil ||
			target.RawQuery != "" || target.ForceQuery || target.Fragment != "" {
			return
		}
		slug, ok := strings.CutPrefix(target.EscapedPath(), location.Path)
		if !ok {
			return
		}
		slug, ok = strings.CutSuffix(slug, "/")
		if !ok {
			return
		}
		decoded, err := decodeTaxonomySlug(slug)
		if err != nil || seen[decoded] {
			return
		}
		label := strings.TrimSpace(anchor.Text())
		count := 0
		if matches := facetCount.FindStringSubmatchIndex(label); matches != nil {
			digits := strings.ReplaceAll(label[matches[2]:matches[3]], ",", "")
			if parsed, err := strconv.Atoi(digits); err == nil {
				count = parsed
			}
			label = strings.TrimSpace(label[:matches[0]])
		}
		if label == "" {
			return
		}
		seen[decoded] = true
		options = append(options, FacetOption{Value: slug, Label: label, Count: count})
	})
	if len(options) == 0 {
		return nil, fmt.Errorf("ASMR18 %s index has no recognizable options", section)
	}
	return options, nil
}

// BrowseFacet loads the taxonomy archive in the chosen category.
func (c *Client) BrowseFacet(ctx context.Context, kind, value, category string, page int) (CatalogPage, error) {
	section, err := taxonomy(kind)
	if err != nil {
		return CatalogPage{}, err
	}
	if _, err := decodeTaxonomySlug(value); err != nil {
		return CatalogPage{}, err
	}
	base, err := url.Parse(BaseURL + "/" + section + "/" + value + "/")
	if err != nil {
		return CatalogPage{}, err
	}
	if err := setCatalogCategory(base, category); err != nil {
		return CatalogPage{}, err
	}
	return c.readCatalog(ctx, base, category, page)
}

// BrowseFiltered requests one page from ASMR18 with all selected conditions applied upstream.
func (c *Client) BrowseFiltered(ctx context.Context, filters CatalogFilters, page int) (CatalogPage, error) {
	keyword := strings.TrimSpace(filters.Keyword)
	facets := []struct {
		kind, key, slug string
	}{
		{kind: "circle", key: "circle", slug: filters.Circle},
		{kind: "va", key: "cv", slug: filters.VA},
		{kind: "tag", key: "tag", slug: filters.Tag},
	}
	query := make(url.Values)
	for _, facet := range facets {
		if facet.slug == "" {
			continue
		}
		decoded, err := decodeTaxonomySlug(facet.slug)
		if err != nil {
			return CatalogPage{}, err
		}
		query.Set(facet.key, decoded)
	}
	if len(query) == 0 {
		if keyword == "" {
			return c.Browse(ctx, filters.Category, page)
		}
		return c.Search(ctx, keyword, filters.Category, page)
	}
	if len(query) == 1 && keyword == "" && len(filters.ExtraTags) == 0 {
		for _, facet := range facets {
			if facet.slug != "" {
				return c.BrowseFacet(ctx, facet.kind, facet.slug, filters.Category, page)
			}
		}
	}
	// WordPress interprets commas and plus signs as operators in taxonomy queries.
	for key := range query {
		if strings.ContainsAny(query.Get(key), ",+") {
			return CatalogPage{}, fmt.Errorf("invalid ASMR18 facet slug")
		}
	}
	if len(filters.ExtraTags) > 0 {
		slugs := append([]string{filters.Tag}, filters.ExtraTags...)
		slices.Sort(slugs)
		for index, slug := range slugs {
			decoded, err := decodeTaxonomySlug(slug)
			if err != nil || strings.ContainsAny(decoded, ",+") || strings.ContainsFunc(decoded, unicode.IsSpace) {
				return CatalogPage{}, fmt.Errorf("invalid ASMR18 tag in intersection")
			}
			slugs[index] = decoded
		}
		query.Set("tag", strings.Join(slugs, "+"))
	}
	if keyword != "" {
		query.Set("s", keyword)
	}
	base, err := url.Parse(BaseURL + "/")
	if err != nil {
		return CatalogPage{}, err
	}
	base.RawQuery = query.Encode()
	if err := setCatalogCategory(base, filters.Category); err != nil {
		return CatalogPage{}, err
	}
	return c.readCatalog(ctx, base, filters.Category, page)
}
