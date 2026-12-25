package views

import (
	"bytes"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestDrawerCopyButtonsExposeWorkNumberAndFullTrackName(t *testing.T) {
	const workno = "RJ01234567"
	const name = "Track \"1\" <雨> & 海"
	track := &db.Track{ID: 13, RelPath: "voice/01.mp3"}
	detail := &db.WorkDetail{
		Work: db.Work{Workno: workno},
		Tree: []*db.TrackTreeNode{{Name: name, Type: "audio", Track: track}},
	}

	var output bytes.Buffer
	if err := WorkDrawer(detail, "", false, nil).Render(t.Context(), &output); err != nil {
		t.Fatal(err)
	}
	doc, err := goquery.NewDocumentFromReader(&output)
	if err != nil {
		t.Fatal(err)
	}
	copySelector := `button[type="button"][data-action="copy-text"]`
	if got := doc.Find(".drawer-toolbar").Find(copySelector).AttrOr("data-copy-text", ""); got != workno {
		t.Errorf("copyable number = %q, want %q", got, workno)
	}
	trackRow := doc.Find(".tree-track-row")
	if got := trackRow.ChildrenFiltered(copySelector).AttrOr("data-copy-text", ""); got != name {
		t.Errorf("copyable track = %q, want %q", got, name)
	}
	if trackRow.ChildrenFiltered(`button[data-action="play-track"]`).Length() != 1 {
		t.Error("missing independent playback control")
	}
}

func TestDLsiteURLResolvesProductOrSearch(t *testing.T) {
	for _, testCase := range []struct {
		name string
		work db.Work
		want string
	}{
		{
			name: "reuse matching product link",
			work: db.Work{Workno: "rj123456", SourceURL: "https://dlsite.com/home/work/%3D/product_id/RJ123456.html?lang=jp"},
			want: "https://dlsite.com/home/work/%3D/product_id/RJ123456.html?lang=jp",
		},
		{
			name: "recover from nonmatching product",
			work: db.Work{Workno: "RJ123456", SourceURL: "https://www.dlsite.com/home/work/=/product_id/RJ654321.html", AgeCategory: dlsite.AgeGeneral},
			want: "https://www.dlsite.com/home/work/=/product_id/RJ123456.html",
		},
		{
			name: "use original work number for untrusted external link",
			work: db.Work{Workno: "A18-001", OriginalWorkno: "BJ12345678", SourceURL: "https://media.example/home/work/=/product_id/BJ12345678.html"},
			want: "https://www.dlsite.com/books/work/=/product_id/BJ12345678.html",
		},
		{
			name: "escape search path",
			work: db.Work{Title: "音葉 A/B"},
			want: "https://www.dlsite.com/home/fsr/=/keyword/%E9%9F%B3%E8%91%89%20A%2FB",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := DLsiteURL(testCase.work); got != testCase.want {
				t.Fatalf("DLsiteURL = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestDrawerHeaderShowsTranslationAndOriginal(t *testing.T) {
	const (
		translatedWorkno = "RJ123456"
		originalWorkno   = "RJ654321"
		originalTitle    = "原作 <em>雨</em> & 海"
		originalCircle   = "原作社团 & 海岸"
		translatedCircle = "译者社团"
	)
	for _, testCase := range []struct {
		name     string
		original *db.OriginalWork
	}{
		{
			name: "local original",
			original: &db.OriginalWork{
				Workno: originalWorkno, Title: originalTitle, CircleName: originalCircle,
			},
		},
		{name: "external original"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			detail := &db.WorkDetail{
				Work: db.Work{
					Workno: translatedWorkno, Title: "译版", CircleName: translatedCircle,
					OriginalWorkno: originalWorkno, AgeCategory: dlsite.AgeGeneral,
				},
				OriginalWork: testCase.original,
				LanguageEditionsJSON: `{
					"10": {"workno": "RJ123456", "label": "简体中文"},
					"2": {"workno": "RJ654321", "label": "日本語"}
				}`,
			}

			var output bytes.Buffer
			if err := drawerHeader(detail).Render(t.Context(), &output); err != nil {
				t.Fatal(err)
			}
			document, err := goquery.NewDocumentFromReader(&output)
			if err != nil {
				t.Fatal(err)
			}
			credits := make(map[string]*goquery.Selection)
			document.Find(".drawer-meta > div").Each(func(_ int, row *goquery.Selection) {
				credits[row.Find("dt").Text()] = row.Find("dd")
			})
			if row := credits["译版社团"]; row == nil || row.Text() != translatedCircle {
				t.Fatal("missing translated circle credit")
			}
			original := credits["原作"]
			if original == nil {
				t.Fatal("missing original work credit")
			}
			if testCase.original != nil {
				button := original.Find(`button[data-action="open-work"][data-workno="` + originalWorkno + `"]`)
				if !strings.Contains(button.Text(), originalTitle) || button.Find("em").Length() != 0 {
					t.Fatalf("local original button did not display the escaped title: %q", button.Text())
				}
				if row := credits["原作社团"]; row == nil || row.Text() != originalCircle {
					t.Fatal("missing original circle credit")
				}
			} else {
				link := original.Find("a")
				href, _ := link.Attr("href")
				if href != "https://www.dlsite.com/home/work/=/product_id/"+originalWorkno+".html" {
					t.Fatalf("original DLsite link = %q", href)
				}
				if credits["原作社团"] != nil {
					t.Fatal("found an original circle credit for a missing original")
				}
			}
			editions := document.Find(`.drawer-editions [data-action="jump-edition"]`)
			if editions.Length() != 2 {
				t.Fatalf("found %d numeric-key language editions, want 2", editions.Length())
			}
			if first := editions.First(); first.AttrOr("data-workno", "") != originalWorkno ||
				first.Find(".drawer-edition-language").Text() != "日本語" {
				t.Fatalf("first language edition = %q", first.Text())
			}
			if last := editions.Last(); last.AttrOr("data-workno", "") != translatedWorkno ||
				last.Find(".drawer-edition-language").Text() != "简体中文" {
				t.Fatalf("second language edition = %q", last.Text())
			}
		})
	}
}

func TestDrawerShowsSiblingEditionsAndMaintainsOriginalChapterControls(t *testing.T) {
	track := &db.Track{ID: 32, Chapters: []db.Chapter{{Title: "雨", Start: 0}, {Title: "海", Start: 15.5}}}
	detail := &db.WorkDetail{
		Work:                db.Work{Workno: "RJ123456", Title: "穏やかな雨"},
		OtherEditionsJSON:   `[{"id":"120001","lang":"CHI_HANS"},{"source_id":"RJ120001"},{"id":120002,"lang":"ENG"}]`,
		TranslationInfoJSON: `{"lang":"JPN"}`,
		Tree: []*db.TrackTreeNode{{Name: "Vol.1", Type: "folder", RelPath: "Vol.1", Children: []*db.TrackTreeNode{
			{Name: "01 雨.mp3", Type: "audio", Track: track},
		}}},
	}
	doc := renderDrawerForNavigation(t, detail)
	if doc.Find(".drawer-edition").Length() != 3 || doc.Find(".drawer-edition[disabled]").AttrOr("data-workno", "") != detail.Workno {
		t.Fatal("missing current edition or duplicated sibling")
	}
	chapter := doc.Find(`[data-detail-chapter="15.5"]`)
	if chapter.AttrOr("data-folder-rel", "") != "Vol.1" || chapter.AttrOr("data-track-id", "") != "32" ||
		chapter.Find("[data-detail-name]").Text() != "海" || chapter.Next().AttrOr("data-copy-text", "") != "海" {
		t.Fatal("chapter controls lost folder scope or original title")
	}
	if doc.Find("[data-detail-translate]").Length() != 1 || doc.Find("[data-action=playlist-add-work]").Length() != 1 {
		t.Fatal("missing detail actions")
	}
}
