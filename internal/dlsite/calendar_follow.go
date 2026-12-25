package dlsite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
)

var calendarSalesDate = regexp.MustCompile(`^販売日:\s*(\d{4}年\d{1,2}月\d{1,2}日)$`)

// FollowQuery selects a maker or actor in one official archive.
// MakerID, if provided, must be the DLsite RG code, not a catalog ID.
type FollowQuery struct {
	Section string
	Kind    string
	Name    string
	MakerID string
}

// FollowRelease is an already published voice work credited to a follow.
type FollowRelease struct {
	Workno      string `json:"workno"`
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
	Section     string `json:"section"`
	Age         int    `json:"age_category"`
}

// FollowReleases uses a verified circle profile where possible. Reassigned
// or missing profiles are looked up by name, with exact credit matching.
func (c *Client) FollowReleases(ctx context.Context, q FollowQuery) ([]FollowRelease, error) {
	q.Name = strings.TrimSpace(q.Name)
	if !validCalendarSection(q.Section) || q.Section == "home" || q.Name == "" ||
		len(q.Name) > 1024 || strings.ContainsFunc(q.Name, unicode.IsControl) ||
		(q.Kind != "va" && q.Kind != "circle") {
		return nil, ErrCalendarQuery
	}
	base := c.opts.BaseURL + "/" + q.Section + "/"
	if q.MakerID != "" {
		if q.Kind != "circle" || ExtractCircleID(q.MakerID) != q.MakerID {
			return nil, ErrCalendarQuery
		}
		location := base + "circle/profile/=/order/release_d/work_type/SOU/ana_flg/off/show_type/1/per_page/50/" +
			editionLanguageOptions + "/maker_id/" + q.MakerID + ".html"
		body, err := c.getBytes(ctx, location, calendarCookie)
		if err == nil {
			releases, err := q.parseFollow(body)
			if err != nil || releases != nil {
				return releases, err
			}
		} else if !errors.Is(err, ErrWorkNotFound) {
			return nil, err
		}
		q.MakerID = ""
	}
	field := "keyword"
	if q.Kind == "va" {
		field = "keyword_creater"
	}
	// The fsr endpoint expects form encoding, including '+' for spaces.
	location := base + "fsr/=/" + field + "/" + url.QueryEscape(`"`+q.Name+`"`) +
		"/work_type/SOU/order/release_d/ana_flg/off/show_type/1/per_page/50/" + editionLanguageOptions
	body, err := c.getBytes(ctx, location, calendarCookie)
	if err != nil {
		return nil, err
	}
	return q.parseFollow(body)
}

func (q FollowQuery) parseFollow(body []byte) ([]FollowRelease, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	releases := []FollowRelease{}
	results := doc.Find("#search_result_list").First()
	if q.MakerID != "" {
		credit := strings.TrimSpace(doc.Find(".prof_maker_name").First().Text())
		switch {
		case credit == "":
			return nil, errors.New("unreadable DLsite circle profile")
		case !strings.EqualFold(credit, q.Name):
			// A nil slice signals that the name needs an exact lookup.
			return nil, nil
		case results.Length() == 0:
			return releases, nil
		}
	} else if !results.HasClass("loading_display_open") {
		return nil, errors.New("unreadable DLsite search page")
	}
	if results.Find(".work_not_found").Length() > 0 {
		return releases, nil
	}
	cards := results.Find("[data-component=search-result-list] [data-component=search-result-item]")
	if cards.Length() == 0 {
		return nil, errors.New("missing DLsite search results")
	}
	seen := make(map[string]bool)
	for _, card := range cards.EachIter() {
		if card.Find(".expected_date").Length() > 0 || !q.matchesCredit(card) {
			continue
		}
		entry, err := parseFollowRelease(card)
		if err != nil {
			return nil, err
		}
		if !seen[entry.Workno] {
			releases = append(releases, entry)
			seen[entry.Workno] = true
		}
	}
	slices.SortStableFunc(releases, func(a, b FollowRelease) int {
		return strings.Compare(b.ReleaseDate, a.ReleaseDate)
	})
	return releases, nil
}

func (q FollowQuery) matchesCredit(card *goquery.Selection) bool {
	if q.MakerID != "" {
		return true
	}
	selector := ".maker_name .author a"
	if q.Kind == "circle" {
		selector = `.maker_name > a[href*="/maker_id/"]`
	}
	for _, credit := range card.Find(selector).EachIter() {
		if strings.EqualFold(strings.TrimSpace(credit.Text()), q.Name) {
			return true
		}
	}
	return false
}

func parseFollowRelease(card *goquery.Selection) (FollowRelease, error) {
	workno := NormalizeWorkno(card.AttrOr("data-list_item_product_id", ""))
	link := card.Find("a[data-component=search-result-title-link]").First()
	target, ok := productLink(link)
	title := strings.TrimSpace(link.Text())
	label := strings.Join(strings.Fields(card.Find(".sales_date").First().Text()), " ")
	match := calendarSalesDate.FindStringSubmatch(label)
	if workno == "" || title == "" || !ok || match == nil {
		return FollowRelease{}, errors.New("unreadable DLsite follow release")
	}
	release, err := time.Parse("2006年1月2日", match[1])
	if err != nil {
		return FollowRelease{}, fmt.Errorf("parse DLsite release date: %w", err)
	}
	section, _, _ := strings.Cut(strings.TrimPrefix(target.Path, "/"), "/")
	// Maniax also links to AIX products in the same search results.
	invalidSection := section != "aix" && (!validCalendarSection(section) || section == "home")
	if invalidSection || target.EscapedPath() != "/"+section+"/work/=/product_id/"+workno+".html" {
		return FollowRelease{}, errors.New("mismatched DLsite release link")
	}
	return FollowRelease{
		Workno: workno, Title: title, ReleaseDate: release.Format(time.DateOnly),
		Section: section, Age: announcementAge(card, section),
	}, nil
}
