package api

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestWorkDrawerServesLocalAttachmentPreviews(t *testing.T) {
	const workno = "RJ01234567"
	const workRel = "[RJ01234567] Audio"
	const previewDir = "特典"
	testCases := []struct {
		name        string
		selector    string
		contentType string
		body        string
		rangeHeader string
	}{
		{name: "表紙.png", selector: "img", contentType: "image/png", body: "image content"},
		{name: "映像 #1.MP4", selector: "video source", contentType: "video/mp4", body: "video content", rangeHeader: "bytes=2-5"},
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, workRel, previewDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range testCases {
		if err := os.WriteFile(filepath.Join(root, workRel, previewDir, testCase.name), []byte(testCase.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default(t.TempDir())
	cfg.AsmrOneEnabled = false
	cfg.AuthEnabled = true
	cfg.WebDAVEnabled = false
	store, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	mediaStorage, err := store.UpsertStorage(ctx, "local", "Voices", root, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertScannedWork(ctx, mediaStorage.ID, workno, "Audio", workRel, dlsite.AgeGeneral, "", nil); err != nil {
		t.Fatal(err)
	}

	router := NewRouter(Dependencies{Store: store, Cfg: cfg, Logger: log.New(io.Discard, "", 0)})
	session := httptest.NewRecorder()
	if _, err := IssueSessionCookie(ctx, session, store, 1); err != nil {
		t.Fatal(err)
	}
	cookie := session.Result().Cookies()[0]
	drawerReq := httptest.NewRequest(http.MethodGet, "/ui/works/"+workno, nil)
	drawerReq.AddCookie(cookie)
	drawer := httptest.NewRecorder()
	router.ServeHTTP(drawer, drawerReq)
	if drawer.Code != http.StatusOK {
		t.Fatalf("drawer status = %d, body %s", drawer.Code, drawer.Body.String())
	}
	document, err := goquery.NewDocumentFromReader(drawer.Body)
	if err != nil {
		t.Fatal(err)
	}
	previews := document.Find("[data-work-attachments] template[data-attachment-media]")
	if previews.Length() != len(testCases) {
		t.Fatalf("found %d previews, want %d", previews.Length(), len(testCases))
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source, ok := previews.Find(testCase.selector).Attr("src")
			if !ok {
				t.Fatalf("missing %s source", testCase.selector)
			}
			parsed, err := url.Parse(source)
			if err != nil || parsed.Query().Get("file") != previewDir+"/"+testCase.name {
				t.Fatalf("attachment URL = %q", source)
			}
			request := httptest.NewRequest(http.MethodGet, source, nil)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated file status = %d", response.Code)
			}
			request.AddCookie(cookie)
			wantStatus, wantBody := http.StatusOK, testCase.body
			if testCase.rangeHeader != "" {
				request.Header.Set("Range", testCase.rangeHeader)
				wantStatus, wantBody = http.StatusPartialContent, testCase.body[2:6]
			}
			response = httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != wantStatus || response.Body.String() != wantBody ||
				response.Header().Get("Content-Type") != testCase.contentType {
				t.Fatalf("attachment = %d, %v, %q", response.Code, response.Header(), response.Body.String())
			}
			if testCase.rangeHeader != "" {
				wantRange := fmt.Sprintf("bytes 2-5/%d", len(testCase.body))
				if got := response.Header().Get("Content-Range"); got != wantRange {
					t.Errorf("content range = %q, want %q", got, wantRange)
				}
			}
			parsed.Path = "/api/works/RJ765432/attachments"
			request = httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
			request.AddCookie(cookie)
			response = httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Errorf("request under another work number returned %d", response.Code)
			}
		})
	}
}
