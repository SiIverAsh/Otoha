package dlsite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// DLsite defaults to Japanese and language-independent editions.
const editionLanguageOptions = "options%5B0%5D/JPN/options%5B1%5D/ENG/" +
	"options%5B2%5D/CHI_HANS/options%5B3%5D/CHI_HANT/options%5B4%5D/KO_KR/" +
	"options%5B5%5D/SPA/options%5B6%5D/GER/options%5B7%5D/FRE/" +
	"options%5B8%5D/IND/options%5B9%5D/ITA/options%5B10%5D/POR/" +
	"options%5B11%5D/SWE/options%5B12%5D/THA/options%5B13%5D/VIE/" +
	"options%5B14%5D/OTL/options%5B15%5D/NM"

var seriesIDPattern = regexp.MustCompile(`^SRI[0-9]+$`)

// SeriesPage lists members in the archive's release order.
type SeriesPage struct {
	Worknos []string
	HasMore bool
}

// ValidStorefront limits product lookups to DLsite's supported stores.
func ValidStorefront(section string) bool {
	switch section {
	case "home", "maniax", "girls", "bl", "books", "soft", "pro":
		return true
	}
	return false
}

// FetchCredits returns only the requested edition's Japanese credits.
func (c *Client) FetchCredits(ctx context.Context, workno, section string) (*Metadata, error) {
	workno = NormalizeWorkno(workno)
	if workno == "" || !ValidStorefront(section) {
		return nil, errors.New("invalid DLsite product or storefront")
	}
	address := c.opts.BaseURL + "/" + section + "/api/=/product.json?workno=" + workno + "&locale=ja_JP"
	body, err := c.getBytes(ctx, address, "")
	if err != nil {
		return nil, err
	}
	// Product responses can contain several unrelated editions.
	var products []struct {
		Workno string `json:"workno"`
	}
	if err := json.Unmarshal(body, &products); err != nil {
		return nil, fmt.Errorf("decode DLsite product identities: %w", err)
	}
	for _, product := range products {
		if strings.EqualFold(product.Workno, workno) {
			return ParseProductJSON(body, workno)
		}
	}
	return nil, ErrWorkNotFound
}

// FetchSeriesPage locates editions by stable series ID instead of title.
func (c *Client) FetchSeriesPage(ctx context.Context, section, seriesID string, page int, ascending bool) (SeriesPage, error) {
	if !ValidStorefront(section) || !seriesIDPattern.MatchString(seriesID) || page < 1 {
		return SeriesPage{}, errors.New("invalid DLsite series or page")
	}
	order := "release_d"
	if ascending {
		order = "release"
	}
	address := fmt.Sprintf("%s/%s/fsr/=/title_id/%s/order/%s/ana_flg/all/%s/from/work.series/page/%d/",
		c.opts.BaseURL, section, seriesID, order, editionLanguageOptions, page)
	body, err := c.getBytes(ctx, address, FormatLocaleCookie("ja_jp"))
	if err != nil {
		return SeriesPage{}, err
	}
	return parseSeriesPage(body, page)
}

func parseSeriesPage(body []byte, page int) (SeriesPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return SeriesPage{}, fmt.Errorf("parse DLsite series: %w", err)
	}
	results := doc.Find("#search_result_img_box").First()
	if results.Length() == 0 {
		return SeriesPage{}, errors.New("missing DLsite series results")
	}
	var selection SeriesPage
	seen := make(map[string]bool)
	for _, card := range results.Find("li[data-component=search-result-item][data-list_item_product_id]").EachIter() {
		workno := NormalizeWorkno(card.AttrOr("data-list_item_product_id", ""))
		if workno != "" && !seen[workno] {
			selection.Worknos = append(selection.Worknos, workno)
			seen[workno] = true
		}
	}
	if page > 1 && len(selection.Worknos) == 0 {
		return SeriesPage{}, errors.New("empty DLsite series page")
	}
	for _, link := range doc.Find(".global_pagination .page_no a[data-value]").EachIter() {
		if value, err := strconv.Atoi(link.AttrOr("data-value", "")); err == nil && value > page {
			selection.HasMore = true
			break
		}
	}
	return selection, nil
}
