package asmrone

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchRejectsConflictingSeriesMember(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.WriteString(w, `{"id":120001,"title":"Another work","source_id":"RJ120001"}`); err != nil {
			t.Error(err)
		}
	}))
	defer source.Close()
	client, err := New(Options{BaseURLs: []string{source.URL}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Fetch(t.Context(), "RJ120002"); err == nil {
		t.Error("accepted a different edition in the requested series slot")
	}
}
