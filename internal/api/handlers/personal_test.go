package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestPersonalDataScopesExportAndRejectsIncompleteReplacement(t *testing.T) {
	api := managementTestAPI(t)
	seedWebHistory(t, api, 1, 1, "RJ100001", "Hidden", dlsite.AgeR18)
	seedWebHistory(t, api, 2, 2, "RJ100002", "Other", dlsite.AgeGeneral)
	ctx := WithUser(t.Context(), &db.User{ID: 1})
	const path = "/api/personal"
	for _, body := range []string{
		`{"sessions":[],"positions":[]}`,
		`{"user_id":2,"sessions":[],"positions":[],"progress":[]}`,
		`{"sessions":[],"positions":[],"progress":[]}{}`,
		`{"sessions":[],"positions":[],"progress":[]`,
	} {
		out := httptest.NewRecorder()
		api.RestorePersonalData(out, httptest.NewRequestWithContext(ctx, http.MethodPut, path, strings.NewReader(body)))
		if out.Code != http.StatusBadRequest && out.Code != http.StatusUnprocessableEntity {
			t.Errorf("invalid backup got %d", out.Code)
		}
	}
	out := httptest.NewRecorder()
	api.PersonalData(out, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
	if out.Code != http.StatusOK || out.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response %d %v", out.Code, out.Header())
	}
	var snapshot personalSnapshot
	if err := json.Unmarshal(out.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.History.Sessions) != 1 || len(snapshot.Works) != 1 || snapshot.Works["RJ100001"].Title != "Hidden" {
		t.Fatalf("wrong account or ratings: %+v", snapshot)
	}
}

func TestWorkRatingsBatchOnlyReturnsKnownRatings(t *testing.T) {
	api := managementTestAPI(t)
	seedWebHistory(t, api, 1, 1, "RJ100001", "Hidden", dlsite.AgeR18)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`["rj100001","RJ999999"]`, http.StatusOK},
		{`[]`, http.StatusBadRequest},
		{`["abc"]`, http.StatusBadRequest},
		{"[" + strings.Repeat(`"RJ100001",`, 500) + `"RJ100001"]`, http.StatusBadRequest},
	} {
		out := httptest.NewRecorder()
		api.WorkRatings(out, httptest.NewRequest(http.MethodPost, "/api/personal/ratings", strings.NewReader(tc.body)))
		if out.Code != tc.status {
			t.Errorf("status %d, want %d", out.Code, tc.status)
		}
		if tc.status == http.StatusOK && strings.TrimSpace(out.Body.String()) != `{"RJ100001":3}` {
			t.Errorf("bad ratings: %s", out.Body)
		}
	}
}
