package handlers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type translationTransport func(*http.Request) (*http.Response, error)

func (f translationTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTranslateBatchesPreservesNameBoundariesAndStopsOnFailure(t *testing.T) {
	names := nameRequest{Target: "zh-CN", Names: make([]string, 17)}
	for index := range names.Names {
		names.Names[index] = "朝"
	}
	batches, err := names.batches()
	if err != nil || len(batches) != 2 || strings.Count(batches[0], "\n") != 15 || batches[1] != "朝" {
		t.Fatalf("unexpected batches %#v %v", batches, err)
	}
	calls := 0
	tr := translationTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "translate.googleapis.com" || r.URL.Query().Get("sl") != "ja" ||
			r.URL.Query().Get("tl") != "en" || r.URL.Query().Get("q") != "朝\n雨" {
			t.Errorf("unexpected request %s", r.URL)
		}
		status := http.StatusOK
		if calls > 1 {
			status = http.StatusTooManyRequests
		}
		return &http.Response{StatusCode: status, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`[[["Morning."],["\nRain"]]]`))}, nil
	})
	lines, err := translateBatches(t.Context(), tr, "en", []string{"朝\n雨"})
	if err != nil || !slices.Equal(lines, []string{"Morning.", "Rain"}) {
		t.Fatalf("translations = %v, %v", lines, err)
	}
	if _, err := translateBatches(t.Context(), tr, "en", []string{"朝\n雨", "空"}); !errors.Is(err, errTranslationLimited) || calls != 2 {
		t.Fatalf("rate limit = %v, calls = %d", err, calls)
	}
}

func TestTranslateNamesRejectsInvalidInputAndMalformedResponses(t *testing.T) {
	api := API{}
	for _, body := range []string{
		`{"target":"xx","names":["朝"]}`,
		`{"target":"en","names":["夜\n朝"]}`,
		`{"target":"en","names":[]}`,
		`{"target":"en","names":["` + strings.Repeat("朝", 500) + `"]}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/translate", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		api.TranslateNames(response, request)
		if response.Code != http.StatusBadRequest || strings.Contains(response.Body.String(), "朝") {
			t.Errorf("input validation response %d: %s", response.Code, response.Body)
		}
	}
	for _, body := range []string{"", `[[]]`, `[[[123]]]`, `[[[null]]]`, `[[["one line"]]]`, `[[["first\n "]]]`, strings.Repeat("x", maxTranslateBytes+1)} {
		response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
		if _, err := readTranslations(response, 2); err == nil {
			t.Error("accepted malformed translations")
		}
	}
}
