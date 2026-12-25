package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestWorkDrawerRendersTrackTreeAndPlaybackData(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.AsmrOneEnabled = false
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})

	const workno = "RJ01234567"
	const title = `音葉 "A" & <B>`
	ctx := t.Context()
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{
		Workno: workno, Title: title, AgeCategory: dlsite.AgeGeneral,
		LanguageEditionsJSON: `[{"workno":"RJ01234567","lang":"JPN","label":"日本語"}]`,
	}, "", false); err != nil {
		t.Fatal(err)
	}
	const attachments = `[
		{"rel_path":"Notes.txt","type":"text","download_url":"https://media.example/notes.txt"},
		{"rel_path":"Bonus/Scene.MP4","type":"other","stream_url":"https://media.example/stream.mp4","download_url":"https://media.example/original.mp4"},
		{"rel_path":"Bonus/Picture.png","type":"image","download_url":"https://media.example/picture.png"},
		{"rel_path":"Unreachable.jpg","type":"image","stream_url":"https://","download_url":"file:///unreachable.jpg"}
	]`
	if err := store.SaveRemoteTracks(ctx, workno, []db.RemoteTrackInput{{
		RelPath:     "Collection/Scene.m4a",
		Duration:    90,
		StreamURL:   "https://media.example/scene.m3u8?quality=high",
		SubtitleURL: "https://media.example/scene.lrc",
	}}, attachments); err != nil {
		t.Fatal(err)
	}
	handler := API{Store: store, Cfg: cfg}

	jsonResponse := httptest.NewRecorder()
	jsonRequest := httptest.NewRequest(http.MethodGet, "/api/works/"+workno, nil)
	jsonRequest.SetPathValue("workno", workno)
	handler.GetWork(jsonResponse, jsonRequest)
	var apiDetail db.WorkDetail
	if err := json.Unmarshal(jsonResponse.Body.Bytes(), &apiDetail); err != nil {
		t.Fatal(err)
	}

	for _, testCase := range []struct {
		name    string
		query   string
		editing bool
	}{
		{name: "view"},
		{name: "edit", query: "?edit=1", editing: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ui/works/"+workno+testCase.query, nil)
			req.SetPathValue("workno", workno)
			response := httptest.NewRecorder()
			handler.WorkDrawer(response, req)

			if response.Code != http.StatusOK {
				t.Fatalf("drawer status %d, body %q", response.Code, response.Body)
			}
			if response.Header().Get("Content-Type") != "text/html; charset=utf-8" || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("drawer headers = %v", response.Header())
			}
			document, err := goquery.NewDocumentFromReader(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			drawer := document.Find("aside.drawer")
			payload, ok := drawer.Attr("data-detail")
			if !ok {
				t.Fatal("drawer playback payload is missing")
			}
			var detail db.WorkDetail
			if err := json.Unmarshal([]byte(payload), &detail); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(detail, apiDetail) {
				t.Fatal("drawer and API returned different work details")
			}
			titleNode := drawer.Find(".drawer-title")
			if titleNode.Text() != title || titleNode.Children().Length() != 0 {
				t.Fatalf("incorrectly escaped title %q", titleNode.Text())
			}
			if titleInput := drawer.Find("#meta-title"); testCase.editing != (titleInput.Length() > 0) {
				t.Fatal("metadata editor visibility did not match requested mode")
			}
			folder := drawer.Find(".tree-folder")
			if folder.Find(".badge-format").Text() != "HLS" || folder.Find(".tree-track-meta .badge").Text() != "字幕" {
				t.Fatal("missing HLS or subtitle badge")
			}
			play := folder.Find("[data-action=play-track]")
			if path, _ := play.Attr("data-folder-rel"); path != "Collection" {
				t.Fatalf("playback folder scope = %q", path)
			}
			if drawer.Find(".drawer-edition-language").Text() != "日本語" ||
				drawer.Find("a[href='https://media.example/notes.txt']").Length() != 1 {
				t.Fatal("missing edition or attachment")
			}

			attachments := drawer.Find("[data-work-attachments]")
			for _, test := range []struct {
				name      string
				selector  string
				attribute string
				want      string
			}{
				{
					name:      "video prefers stream URL",
					selector:  "template[data-attachment-media] video[controls] source[type='video/mp4']",
					attribute: "src",
					want:      "https://media.example/stream.mp4",
				},
				{
					name:      "video original link uses download URL",
					selector:  "a[aria-label='打开原文件 Bonus/Scene.MP4']",
					attribute: "href",
					want:      "https://media.example/original.mp4",
				},
				{
					name:      "image falls back to download URL",
					selector:  "template[data-attachment-media] img[alt='Bonus/Picture.png']",
					attribute: "src",
					want:      "https://media.example/picture.png",
				},
			} {
				t.Run(test.name, func(t *testing.T) {
					node := attachments.Find(test.selector)
					if got := node.AttrOr(test.attribute, ""); node.Length() != 1 || got != test.want {
						t.Fatalf("matched %d nodes with %s %q, want one with %q", node.Length(), test.attribute, got, test.want)
					}
				})
			}
			if attachments.Find("img[alt='Unreachable.jpg'], a[aria-label='打开原文件 Unreachable.jpg']").Length() != 0 {
				t.Fatal("attachment with invalid media URLs rendered a preview or link")
			}
		})
	}

	req := httptest.NewRequest(http.MethodGet, "/ui/works/RJ000001", nil)
	req.SetPathValue("workno", "RJ000001")
	response := httptest.NewRecorder()
	handler.WorkDrawer(response, req)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing work drawer status = %d", response.Code)
	}
}

func TestWorkDrawerRejectsWorkOutsideRequestedRating(t *testing.T) {
	handler := managementTestAPI(t)
	const workno = "RJ000951"
	work := &dlsite.Metadata{Workno: workno, Title: "Restricted", AgeCategory: dlsite.AgeR18}
	if err := handler.Store.SaveMetadata(t.Context(), work, "", false); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/ui/works/"+workno+"?age=general", nil)
	req.SetPathValue("workno", workno)
	response := httptest.NewRecorder()
	handler.WorkDrawer(response, req)
	if response.Code != http.StatusForbidden {
		t.Errorf("got status %d, wanted the general-only drawer to reject the work", response.Code)
	}
}
