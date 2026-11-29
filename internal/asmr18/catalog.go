package asmr18

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// CatalogPage contains work cards from one ASMR18 catalog page.
type CatalogPage struct {
	Works   []dlsite.Metadata
	HasNext bool
}

func catalogPageURL(category string, page int) (*url.URL, error) {
	if !validCatalogCategory(category) {
		return nil, fmt.Errorf("invalid ASMR18 category")
	}
	base, err := url.Parse(BaseURL + "/" + category + "/")
	if err != nil {
		return nil, err
	}
	return paginatedCatalogURL(base, page)
}

func validCatalogCategory(category string) bool {
	return category == "allages" || category == "boys" || category == "girls"
}

func setCatalogCategory(location *url.URL, category string) error {
	if category == "" {
		return nil
	}
	if !validCatalogCategory(category) {
		return fmt.Errorf("invalid ASMR18 category")
	}
	query := location.Query()
	query.Set("category_name", category)
	location.RawQuery = query.Encode()
	return nil
}

// Browse loads the requested category page without requesting individual works.
func (c *Client) Browse(ctx context.Context, category string, page int) (CatalogPage, error) {
	base, err := catalogPageURL(category, 1)
	if err != nil {
		return CatalogPage{}, err
	}
	return c.readCatalog(ctx, base, category, page)
}

// Search loads one page of the site's public keyword search in the selected category.
func (c *Client) Search(ctx context.Context, keyword, category string, page int) (CatalogPage, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return CatalogPage{}, fmt.Errorf("missing ASMR18 search keyword")
	}
	base, err := url.Parse(BaseURL + "/")
	if err != nil {
		return CatalogPage{}, err
	}
	base.RawQuery = url.Values{"s": {keyword}}.Encode()
	if err := setCatalogCategory(base, category); err != nil {
		return CatalogPage{}, err
	}
	return c.readCatalog(ctx, base, category, page)
}

func paginatedCatalogURL(base *url.URL, page int) (*url.URL, error) {
	if page < 1 {
		return nil, fmt.Errorf("invalid page")
	}
	location := *base
	if page > 1 {
		suffix := "page/" + strconv.Itoa(page) + "/"
		location.Path += suffix
		if location.RawPath != "" {
			location.RawPath += suffix
		}
	}
	return &location, nil
}

func (c *Client) readCatalog(ctx context.Context, base *url.URL, category string, page int) (CatalogPage, error) {
	location, err := paginatedCatalogURL(base, page)
	if err != nil {
		return CatalogPage{}, err
	}
	body, err := c.get(ctx, location.String())
	if err != nil {
		return CatalogPage{}, err
	}

	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return CatalogPage{}, err
	}
	main := doc.Find("#main").First()
	primary := main.Find(".post-list").First()
	if base.Query().Has("s") {
		if doc.Find("body.search-no-results").Length() != 0 {
			return CatalogPage{}, nil
		}
		if doc.Find("body.search-results").Length() == 0 {
			return CatalogPage{}, fmt.Errorf("ASMR18 did not return a search results page")
		}
	}

	addressPrefix := BaseURL + "/"
	if category != "" {
		addressPrefix += category + "/"
	}
	var result CatalogPage
	seen := make(map[string]bool)
	primary.Find("a[href]").Each(func(_ int, anchor *goquery.Selection) {
		href, _ := anchor.Attr("href")
		target, err := location.Parse(strings.TrimSpace(href))
		if err != nil {
			return
		}
		canonical, err := PageURL(target.String())
		if err != nil || !strings.HasPrefix(canonical, addressPrefix) || seen[canonical] {
			return
		}
		seen[canonical] = true
		workno := dlsite.NormalizeWorkno(path.Base(target.Path))
		image := anchor.Find("img").First()
		age := dlsite.AgeR18
		if strings.HasPrefix(canonical, BaseURL+"/allages/") {
			age = dlsite.AgeGeneral
		}
		result.Works = append(result.Works, dlsite.Metadata{
			Workno:      workno,
			Title:       catalogTitle(anchor, image, workno),
			AgeCategory: age,
			CoverURL:    catalogCover(location, image),
			SourceURL:   canonical,
			Source:      "asmr18",
		})
	})
	if len(result.Works) == 0 {
		if main.Find(".no-results, .not-found").Length() > 0 ||
			(base.Query().Has("category_name") && primary.Length() != 0 && primary.Find("a[href]").Length() == 0) {
			return CatalogPage{}, nil
		}
		return CatalogPage{}, fmt.Errorf("ASMR18 catalog page %d has no recognizable work cards", page)
	}

	nextPage, err := paginatedCatalogURL(base, page+1)
	if err == nil {
		links := doc.Find("link[rel~='next'], #main a[rel~='next'], #main a.nextpostslink, #main a.next.page-numbers, #main a.page.larger")
		result.HasNext = links.FilterFunction(func(_ int, anchor *goquery.Selection) bool {
			href, _ := anchor.Attr("href")
			target, err := location.Parse(strings.TrimSpace(href))
			return err == nil && target.User == nil && target.Scheme == nextPage.Scheme &&
				target.Host == nextPage.Host && target.Path == nextPage.Path &&
				target.Query().Encode() == nextPage.Query().Encode()
		}).Length() > 0
	}
	return result, nil
}

func catalogTitle(anchor, image *goquery.Selection, workno string) string {
	if title := strings.TrimSpace(anchor.ChildrenFiltered("span:not(.post-list-time)").First().Text()); title != "" {
		return title
	}
	content := anchor.Clone()
	content.Find(".post-list-time").Remove()
	if title := strings.TrimSpace(content.Text()); title != "" {
		return title
	}
	alt, _ := image.Attr("alt")
	if title := strings.TrimSpace(alt); title != "" {
		return title
	}
	title, _ := anchor.Attr("title")
	if title = strings.TrimSpace(title); title != "" {
		return title
	}
	return workno
}

func catalogCover(location *url.URL, image *goquery.Selection) string {
	for _, attr := range []string{"data-src", "data-lazy-src", "src"} {
		raw, _ := image.Attr(attr)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		address, err := location.Parse(raw)
		if err != nil || address.Scheme != "https" || address.User != nil {
			continue
		}
		if address.Host == "img.dlsite.jp" || address.Host == location.Host {
			return address.String()
		}
	}
	return ""
}
