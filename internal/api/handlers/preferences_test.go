package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestNormalizeMirrorOnlyAcceptsHTTPSBases(t *testing.T) {
	for raw, expected := range map[string]string{
		"  ":                               "",
		" HTTPS://API.EXAMPLE.ORG/proxy/ ": "https://api.example.org/proxy",
		"https://api.example.org:8443/":    "https://api.example.org:8443",
		"https://[2001:db8::1]:443/api":    "https://[2001:db8::1]:443/api",
	} {
		if result, err := NormalizeMirror(raw); err != nil || result != expected {
			t.Errorf("NormalizeMirror(%q) = %q, %v", raw, result, err)
		}
	}
	for _, raw := range []string{
		"http://example.org", "https://user:pass@example.org", "https://@example.org",
		"https://example.org?token=x", "https://example.org?", "https://example.org#section",
		"https://example.org#", "https:///api", "example.org", "https://example.org:70000",
		"https://example.org:0", "https://example.org:", "https://example.org/a b", "https://example.org\n/",
		"https://bad..label", "https://example.org/../admin", "https://example.org/%2e%2e/etc",
		"https://bad_.example", "https://example.org/path%0a", "https://example.org\\path",
	} {
		if _, err := NormalizeMirror(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestSetMirrorPersistsOneBaseAndRestoresAutomaticMode(t *testing.T) {
	api := managementTestAPI(t)
	for _, test := range []struct {
		payload  string
		status   int
		expected []string
	}{
		{`{"url":"https://API.Example.org/base/"}`, http.StatusOK, []string{"https://api.example.org/base"}},
		{`{"url":"https://user:private@example.org/"}`, http.StatusBadRequest, []string{"https://api.example.org/base"}},
		{`{}`, http.StatusBadRequest, []string{"https://api.example.org/base"}},
		{`{"url":""}`, http.StatusOK, nil},
	} {
		request := httptest.NewRequest(http.MethodPut, "/api/preferences/mirror", strings.NewReader(test.payload))
		rec := httptest.NewRecorder()
		api.SetMirror(rec, request)
		if rec.Code != test.status || strings.Contains(rec.Body.String(), "private") {
			t.Fatalf("status=%d response=%s", rec.Code, rec.Body)
		}
		cfg, err := config.Load(api.Cfg.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.AsmrOneBaseURLs, test.expected) ||
			!slices.Equal(api.Cfg.Snapshot().AsmrOneBaseURLs, test.expected) {
			t.Errorf("saved mirrors %v, expected %v", cfg.AsmrOneBaseURLs, test.expected)
		}
	}
	request := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(
		`{"asmrone_base_urls":["https://example.org","http://bad.example"]}`))
	rec := httptest.NewRecorder()
	api.UpdateSettings(rec, request)
	if rec.Code != http.StatusBadRequest || len(api.Cfg.Snapshot().AsmrOneBaseURLs) != 0 {
		t.Error("settings endpoint bypassed mirror validation")
	}
}

func TestPreferencesRequireAdmin(t *testing.T) {
	api := managementTestAPI(t)
	for _, handler := range []http.HandlerFunc{api.ClearCovers, api.SetMirror, api.UpdateSettings} {
		request := httptest.NewRequest(http.MethodPut, "/api/preferences/mirror", strings.NewReader(`{"url":""}`))
		request = request.WithContext(WithUser(request.Context(), &db.User{ID: 2, Username: "listener"}))
		rec := httptest.NewRecorder()
		handler(rec, request)
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-admin request returned %d", rec.Code)
		}
	}
}

func TestClearCoversRestrictsDeletionToRegenerableCacheFiles(t *testing.T) {
	api := managementTestAPI(t)
	dir := api.Cfg.CoversDir()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const remote = "https://img.dlsite.jp/cached.jpg"
	outside := filepath.Join(t.TempDir(), "RJ123458.jpg")
	for _, test := range []struct {
		workno, path, source string
	}{
		{"RJ123456", filepath.Join(dir, "RJ123456.jpg"), remote},
		{"RJ123457", filepath.Join(dir, "RJ123457.png"), ""},
		{"RJ123458", outside, remote},
		{"RJ123459", filepath.Join(dir, "photo.jpg"), remote},
		{"RJ123460", filepath.Join(dir, "RJ123460.jpg.tmp"), remote},
		{"RJ123461", filepath.Join(dir, "RJ123461.jpg"), "file:///local"},
	} {
		if err := os.WriteFile(test.path, []byte("cover fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		metadata := &dlsite.Metadata{Workno: test.workno, Title: "Cover", CoverURL: test.source}
		if err := api.Store.SaveMetadata(t.Context(), metadata, test.path, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, expected := range []int{1, 0} {
		rec := httptest.NewRecorder()
		api.ClearCovers(rec, httptest.NewRequest(http.MethodDelete, "/api/cache/covers", nil))
		var result struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil ||
			rec.Code != http.StatusOK || result.Count != expected {
			t.Fatalf("cover cleanup count=%d status=%d err=%v", result.Count, rec.Code, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "RJ123456.jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache file still exists: %v", err)
	}
	for _, name := range []string{"RJ123457.png", "photo.jpg", "RJ123460.jpg.tmp", "RJ123461.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error(err)
	}
}

func TestClearCoversNeverFollowsLinks(t *testing.T) {
	for _, directory := range []bool{false, true} {
		api := managementTestAPI(t)
		outside := t.TempDir()
		dir := api.Cfg.CoversDir()
		path := filepath.Join(dir, "RJ123456.jpg")
		target := filepath.Join(outside, "RJ123456.jpg")
		if err := os.WriteFile(target, []byte("local"), 0o600); err != nil {
			t.Fatal(err)
		}
		var err error
		if directory {
			err = os.Symlink(outside, dir)
		} else {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			err = os.Symlink(target, path)
		}
		if err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		metadata := &dlsite.Metadata{Workno: "RJ123456", Title: "Cover", CoverURL: "https://img.dlsite.jp/cover.jpg"}
		if err := api.Store.SaveMetadata(t.Context(), metadata, path, false); err != nil {
			t.Fatal(err)
		}
		count, err := api.clearCachedCovers(t.Context(), api.Cfg.Snapshot())
		if count != 0 || (err != nil) != directory {
			t.Errorf("directory link=%t count=%d err=%v", directory, count, err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Error(err)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Error(err)
		}
	}
}
