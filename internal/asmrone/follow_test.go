package asmrone

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

func TestFollowedWorksChecksArchiveIdentityAndAdditionOrder(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/api/circles/":
			body = `[{"id":5,"name":"Name"},{"id":8,"name":"Another"}]`
		case "/api/circles/5/works":
			if r.URL.Query().Get("order") != "create_date" || r.URL.Query().Get("sort") != "desc" ||
				r.URL.Query().Get("includeTranslationWorks") != "true" || r.URL.Query().Get("pageSize") != "30" {
				t.Errorf("unexpected archive query %s", r.URL.RawQuery)
			}
			body = `{"works":[
				{"id":12,"title":"New","circle":{"id":5,"name":"Renamed"}},
				{"id":13,"title":"Other","circle":{"id":8,"name":"Name"}}],
				"pagination":{"currentPage":1,"pageSize":30,"totalCount":31}}`
		case "/api/vas/voice-1/works":
			body = `{"works":[
				{"id":14,"title":"Other","vas":[{"id":"voice-2","name":"Voice"}]},
				{"id":15,"title":"New","age_category_string":"general","vas":[{"id":"voice-1","name":"Voice"}]}],
				"pagination":{"currentPage":2,"pageSize":30,"totalCount":32}}`
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer origin.Close()
	client, err := New(Options{BaseURLs: []string{origin.URL}, MinInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	circle, err := client.FollowedWorks(t.Context(), "circle", "Name", "", 1)
	if err != nil || circle.Archive != "5" || len(circle.Works) != 1 || !circle.HasNext ||
		circle.Works[0].Workno != "RJ000012" || circle.Works[0].AgeCategory != dlsite.AgeUnknown {
		t.Errorf("circle=%+v err=%v", circle, err)
	}
	actor, err := client.FollowedWorks(t.Context(), "va", "Voice", "voice-1", 2)
	if err != nil || len(actor.Works) != 1 || actor.HasNext || actor.Works[0].Workno != "RJ000015" ||
		actor.Works[0].AgeCategory != dlsite.AgeGeneral {
		t.Errorf("actor=%+v err=%v", actor, err)
	}
	if _, err := client.FollowedWorks(t.Context(), "va", "Voice", "../circle/7", 1); err == nil {
		t.Error("accepted unsafe archive id")
	}
}
