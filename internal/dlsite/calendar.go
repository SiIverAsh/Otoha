package dlsite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	calendarCookie  = "locale=ja-jp; adultchecked=1"
	maxCalendarPage = 100
)

// ErrCalendarQuery marks an unsupported storefront, date, page or credit.
var ErrCalendarQuery = errors.New("invalid DLsite calendar query")

var announcementDate = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2}日|[上中下]旬)\s*発売予定$`)

// CalendarQuery selects one ten-day window and one source page.
type CalendarQuery struct {
	Month   string
	Section string
	Season  int
	Page    int
}

// Announcement contains only the official voice preview and its credits.
// An empty ReleaseDate indicates that only the season was announced.
type Announcement struct {
	Workno      string   `json:"workno"`
	Title       string   `json:"title"`
	Section     string   `json:"section"`
	Circle      string   `json:"circle"`
	Actors      []string `json:"actors"`
	Description string   `json:"description"`
	Cover       string   `json:"cover"`
	ReleaseDate string   `json:"release_date"`
	Age         int      `json:"age_category"`
	Month       string   `json:"month"`
	Season      int      `json:"season"`
}

// CalendarPage preserves partial results when an individual card is malformed.
type CalendarPage struct {
	Announcements []Announcement `json:"announcements"`
	HasNext       bool           `json:"has_next"`
	Skipped       int            `json:"skipped"`
}

func validCalendarSection(section string) bool {
	return section == "home" || section == "maniax" || section == "girls" || section == "bl"
}

func seasonName(day int) string {
	switch day {
	case 1:
		return "上旬"
	case 11:
		return "中旬"
	case 21:
		return "下旬"
	}
	return ""
}

// FetchCalendar reads one page, building the path locally even for later
// pages. Source-provided pagination URLs are never fetched.
func (c *Client) FetchCalendar(ctx context.Context, q CalendarQuery) (CalendarPage, error) {
	month, err := time.Parse("2006-01", q.Month)
	if err != nil || month.Year() < 1 || !validCalendarSection(q.Section) ||
		seasonName(q.Season) == "" || q.Page < 1 || q.Page > maxCalendarPage {
		return CalendarPage{}, ErrCalendarQuery
	}
	location := fmt.Sprintf("%s/%s/announce/list/=/year/%d/mon/%d/season/%02d",
		c.opts.BaseURL, q.Section, month.Year(), month.Month(), q.Season)
	if q.Page > 1 {
		location += "/page/" + strconv.Itoa(q.Page)
	}
	body, err := c.getBytes(ctx, location, calendarCookie)
	if err != nil {
		return CalendarPage{}, err
	}
	return q.parse(body, month)
}

func (q CalendarQuery) parse(body []byte, month time.Time) (CalendarPage, error) {
	page := CalendarPage{Announcements: []Announcement{}}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return page, err
	}
	empty := strings.TrimSpace(doc.Find("#main_inner .title_message_only").First().Text())
	if q.Page == 1 && empty == "販売予定作品はありません" {
		return page, nil
	}
	wrapper := doc.Find("#ana_work_wrapper").First()
	heading := strings.TrimSpace(wrapper.Find(".work_update").First().Text())
	cards := wrapper.Find(".n_worklist_item")
	if !strings.HasPrefix(heading, month.Format("2006年01月")+seasonName(q.Season)) || cards.Length() == 0 {
		return page, errors.New("DLsite calendar layout or period changed")
	}
	page.HasNext, err = calendarHasNext(wrapper, q.Page)
	if err != nil {
		return page, err
	}
	for _, card := range cards.EachIter() {
		work, valid := q.parseCard(card)
		if !valid {
			page.Skipped++
		} else if work != nil {
			page.Announcements = append(page.Announcements, *work)
		}
	}
	if page.Skipped == cards.Length() {
		return page, errors.New("no readable DLsite announcement cards")
	}
	return page, nil
}

func calendarHasNext(wrapper *goquery.Selection, page int) (bool, error) {
	pager := wrapper.Find(".global_pagination .page_no").First()
	if page == 1 && pager.Children().Length() == 0 && strings.TrimSpace(pager.Text()) == "" {
		return false, nil
	}
	if strings.TrimSpace(pager.Find("strong").First().Text()) != strconv.Itoa(page) {
		return false, errors.New("DLsite preview page mismatch")
	}
	hasLink, hasLater := false, false
	for _, anchor := range pager.Find("a[data-value]").EachIter() {
		n, err := strconv.Atoi(anchor.AttrOr("data-value", ""))
		if err != nil || n < 1 {
			continue
		}
		if n == page+1 && page < maxCalendarPage {
			return true, nil
		}
		hasLink, hasLater = true, hasLater || n > page
	}
	if !hasLink || hasLater {
		return false, errors.New("invalid DLsite preview pagination")
	}
	return false, nil
}

func (q CalendarQuery) parseDate(value string) (string, bool) {
	match := announcementDate.FindStringSubmatch(value)
	if match == nil {
		return "", false
	}
	month, err := time.Parse("2006-1", match[1]+"-"+match[2])
	if err != nil || month.Format("2006-01") != q.Month {
		return "", false
	}
	if match[3] == seasonName(q.Season) {
		return "", true
	}
	date, err := time.Parse("2006-01-2", q.Month+"-"+strings.TrimSuffix(match[3], "日"))
	if err != nil || date.Day() < q.Season || (q.Season != 21 && date.Day() >= q.Season+10) {
		return "", false
	}
	return date.Format(time.DateOnly), true
}

func calendarImage(card *goquery.Selection) (string, bool) {
	img := card.Find(".work_thumb_inner > img").First()
	raw := normalizeCoverURL(img.AttrOr("data-src", img.AttrOr("src", "")))
	imagePath := strings.TrimPrefix(raw, "https://www.dlsite.com")
	if raw == "" || (strings.HasPrefix(imagePath, "/images/web/") && strings.HasSuffix(imagePath, "/no_img_main.gif")) {
		return "", true
	}
	u, err := url.Parse(raw)
	return raw, err == nil && u.Scheme == "https" && u.Host == "img.dlsite.jp" && u.User == nil
}

func productLink(link *goquery.Selection) (*url.URL, bool) {
	base := url.URL{Scheme: "https", Host: "www.dlsite.com", Path: "/"}
	target, err := base.Parse(strings.TrimSpace(link.AttrOr("href", "")))
	return target, err == nil && target.Scheme == "https" && target.Host == base.Host && target.User == nil
}

func announcementAge(card *goquery.Selection, section string) int {
	switch {
	case card.Find(".icon_R15").Length() > 0:
		return AgeR15
	case card.Find(".icon_ADL, .icon_R18").Length() > 0:
		return AgeR18
	case section == "home" || card.Find(".icon_GEN").Length() > 0:
		return AgeGeneral
	default:
		return AgeR18
	}
}

// A nil work with valid=true is a recognized non-audio or expired card.
func (q CalendarQuery) parseCard(card *goquery.Selection) (*Announcement, bool) {
	category := card.Find(".work_category").First()
	if !category.HasClass("type_SOU") {
		return nil, category.Length() > 0
	}
	label := strings.Join(strings.Fields(card.Find(".expected_date").First().Text()), " ")
	if label == "販売中" || strings.HasSuffix(label, "未定") {
		return nil, true
	}
	date, ok := q.parseDate(label)
	if !ok {
		return nil, false
	}
	link := card.Find(".work_name > a[href]").First()
	title := strings.TrimSpace(link.Text())
	target, ok := productLink(link)
	if !ok || title == "" {
		return nil, false
	}
	workno := strings.TrimSuffix(path.Base(target.Path), ".html")
	if !strings.HasPrefix(workno, "RJ") || NormalizeWorkno(workno) != workno ||
		target.String() != "https://www.dlsite.com/"+q.Section+"/announce/=/product_id/"+workno+".html" {
		return nil, false
	}
	cover, ok := calendarImage(card)
	if !ok {
		return nil, false
	}
	var actors []string
	for _, actor := range card.Find(".maker_name .author a").EachIter() {
		actors = append(actors, actor.Text())
	}
	return &Announcement{
		Workno: workno, Title: title, Section: q.Section, Cover: cover,
		Circle: strings.TrimSpace(card.Find(".maker_name > a").First().Text()),
		Actors: dedupeStrings(actors), Description: strings.TrimSpace(card.Find(".work_text").First().Text()),
		ReleaseDate: date, Age: announcementAge(card, q.Section), Month: q.Month, Season: q.Season,
	}, true
}

// CalendarReleased distinguishes a confirmed sale from a preorder or a
// missing product. A malformed response must not advance the checkpoint.
func (c *Client) CalendarReleased(ctx context.Context, section, workno string) (bool, error) {
	if !validCalendarSection(section) || !strings.HasPrefix(workno, "RJ") || NormalizeWorkno(workno) != workno {
		return false, ErrCalendarQuery
	}
	location := c.opts.BaseURL + "/" + section + "/api/=/product.json?workno=" + workno + "&locale=ja_JP"
	body, err := c.getBytes(ctx, location, "")
	if errors.Is(err, ErrWorkNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var products []struct {
		Workno      string `json:"workno"`
		OnSale      *int   `json:"on_sale"`
		Reservation *bool  `json:"is_reserve_work"`
	}
	if err := json.Unmarshal(body, &products); err != nil {
		return false, fmt.Errorf("decode sale status: %w", err)
	}
	if products != nil && len(products) == 0 {
		return false, nil
	}
	for _, product := range products {
		if strings.EqualFold(product.Workno, workno) && product.OnSale != nil && product.Reservation != nil {
			return *product.OnSale == 1 && !*product.Reservation, nil
		}
	}
	return false, errors.New("missing DLsite sale status for requested edition")
}
