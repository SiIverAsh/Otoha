package scrape

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/search"
)

func TestNewASMR18SyncSkipsBindingsAndFindsNewWorksOnLaterPages(t *testing.T) {
	ctx := context.Background()
	store := asmr18TestStore(t)
	urls := asmr18TestURLs(3)
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: "RJ000001", Title: "Existing without tracks"}, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO asmr18_work(workno,page_url,fetched_at) VALUES(?,?,?)`, "RJ000001", urls[0], 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveASMR18Work(ctx, &dlsite.Metadata{Workno: "RJ000002", Title: "Existing with tracks"}, urls[1], []db.RemoteTrackInput{{RelPath: "existing.m3u8", StreamURL: "https://cdn3.cloudintech.net/file/existing.m3u8"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMetadata(ctx, &dlsite.Metadata{Workno: "RJ000004", AsmrOneID: 4, Title: "ASMR.one title"}, "", true); err != nil {
		t.Fatal(err)
	}
	index := search.Open(filepath.Join(t.TempDir(), "index.bleve"))
	t.Cleanup(func() { index.Close() })
	if degraded, message := index.IsDegraded(); degraded {
		t.Fatal(message)
	}
	const boysURL = "https://asmr18.fans/boys/rj000004/"
	const girlsURL = "https://asmr18.fans/girls/rj000005/"
	fake := &fakeASMR18Source{list: func(_ context.Context, category string, page int) ([]string, bool, error) {
		switch category {
		case "allages":
			if page == 1 {
				return urls[:2], true, nil
			}
			return urls[2:], false, nil
		case "boys":
			return []string{"https://asmr18.fans/boys/rj000003/", boysURL}, false, nil
		default:
			return []string{girlsURL}, false, nil
		}
	}}
	var lastProgress ASMR18Progress
	var lastCategory string
	progress, err := syncNewASMR18Works(ctx, store, index, fake, func(category string, p ASMR18Progress) {
		if p.Tracks < lastProgress.Tracks {
			t.Fatalf("track count went backwards between categories: %d then %d", lastProgress.Tracks, p.Tracks)
		}
		lastCategory, lastProgress = category, p
	})
	if err != nil || progress.Inserted != 2 || progress.Merged != 1 || progress.Skipped != 3 || progress.Tracks != 3 {
		t.Fatalf("unexpected sync result: %+v, %v", progress, err)
	}
	if !slices.Equal(fake.calls, []string{urls[2], boysURL, girlsURL}) || slices.Contains(fake.probes, true) {
		t.Fatalf("unexpected detail requests: %v, media probes: %v", fake.calls, fake.probes)
	}
	if lastCategory != "girls" || lastProgress.CurrentPage != 1 || lastProgress.Tracks != 3 {
		t.Fatalf("unexpected last progress: %s, %+v", lastCategory, lastProgress)
	}
	usable, err := store.ListASMR18Worknos(ctx, false)
	if err != nil || len(usable) != 4 || slices.Contains(usable, "RJ000001") {
		t.Fatalf("unexpected sources with tracks: %v, %v", usable, err)
	}
	crossSource, err := store.GetWorkDetail(ctx, "RJ000004", 1)
	if err != nil || crossSource.Title != "ASMR.one title" || crossSource.AsmrOneID != 4 || crossSource.ASMR18SourceURL != boysURL {
		t.Fatalf("existing ASMR.one metadata was not preserved: %+v, %v", crossSource, err)
	}
	for _, workno := range []string{"RJ000001", "RJ000003", "RJ000005"} {
		matches, err := index.Search(workno, 10)
		if err != nil || !slices.Contains(matches.Worknos, workno) {
			t.Fatalf("missing search document for %s: %+v, %v", workno, matches, err)
		}
	}
}

func TestNewASMR18SyncStopsAfterThreeConsecutivePagesWithoutNewWorks(t *testing.T) {
	ctx := t.Context()
	store := asmr18TestStore(t)
	const known = "rj000001"
	const added = "rj000002"
	const unavailable = "rj000003"
	knownURL := "https://asmr18.fans/allages/" + known + "/"
	knownWork := fakeASMR18Work(knownURL)
	knownTracks := []db.RemoteTrackInput{{RelPath: "known.m3u8", StreamURL: knownWork.Tracks[0].URL}}
	if _, err := store.SaveASMR18Work(ctx, &knownWork.Metadata, knownURL, knownTracks); err != nil {
		t.Fatal(err)
	}

	pages := map[string][]string{
		"allages": {known, known, known},
		"boys":    {known, known, added, known, known, known},
		"girls":   {known, known, unavailable, unavailable, known, known},
	}
	visited := make(map[string]int)
	missingURL := "https://asmr18.fans/girls/" + unavailable + "/"
	failure := &asmr18.HTTPError{StatusCode: http.StatusNotFound}
	fake := &fakeASMR18Source{
		list: func(_ context.Context, category string, page int) ([]string, bool, error) {
			categoryPages := pages[category]
			if page > len(categoryPages) {
				t.Fatalf("requested %s page %d after three pages without new works", category, page)
			}
			visited[category]++
			return []string{"https://asmr18.fans/" + category + "/" + categoryPages[page-1] + "/"}, true, nil
		},
		fetch: func(_ context.Context, url string, _ asmr18.FetchOptions) (*asmr18.Work, error) {
			if url == missingURL {
				return nil, failure
			}
			return fakeASMR18Work(url), nil
		},
	}
	progress, err := syncNewASMR18Works(ctx, store, nil, fake, nil)
	if !errors.Is(err, failure) || progress.Inserted != 1 || progress.Failures != 1 {
		t.Fatalf("unexpected result: %+v, %v", progress, err)
	}
	for category, categoryPages := range pages {
		if visited[category] != len(categoryPages) {
			t.Errorf("%s: visited %d pages, want %d", category, visited[category], len(categoryPages))
		}
	}
	if !slices.Equal(fake.calls, []string{"https://asmr18.fans/boys/" + added + "/", missingURL}) {
		t.Fatalf("unexpected detail requests: %v", fake.calls)
	}
}

func TestNewASMR18SyncContinuesAfterOrdinaryFailuresButStopsOnRestriction(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		inserted int
		visited  []string
	}{
		{"missing work", http.StatusNotFound, 2, []string{"allages", "boys", "girls"}},
		{"rate limited", http.StatusTooManyRequests, 0, []string{"allages"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := asmr18TestStore(t)
			urls := map[string]string{
				"allages": "https://asmr18.fans/allages/rj000001/",
				"boys":    "https://asmr18.fans/boys/rj000002/",
				"girls":   "https://asmr18.fans/girls/rj000003/",
			}
			failure := &asmr18.HTTPError{StatusCode: tc.status}
			var visited []string
			fake := &fakeASMR18Source{
				list: func(_ context.Context, category string, _ int) ([]string, bool, error) {
					visited = append(visited, category)
					return []string{urls[category]}, false, nil
				},
				fetch: func(_ context.Context, raw string, _ asmr18.FetchOptions) (*asmr18.Work, error) {
					if raw == urls["allages"] {
						return nil, failure
					}
					return fakeASMR18Work(raw), nil
				},
			}
			progress, err := syncNewASMR18Works(ctx, store, nil, fake, nil)
			if !errors.Is(err, failure) || progress.Inserted != tc.inserted || progress.Failures != 1 || !slices.Equal(visited, tc.visited) {
				t.Fatalf("unexpected result: %+v, visited %v, error %v", progress, visited, err)
			}
			if _, err := store.GetWorkDetail(ctx, "RJ000001", 1); !errors.Is(err, db.ErrNotFound) {
				t.Fatalf("failed ASMR18 request created a work: %v", err)
			}
		})
	}
}

func TestNewASMR18SyncPreservesBindingSavedWhileFetching(t *testing.T) {
	ctx := context.Background()
	store := asmr18TestStore(t)
	const page = "https://asmr18.fans/allages/rj000001/"
	const manualPage = "https://asmr18.fans/boys/rj000001/"
	const manualMedia = "https://cdn3.cloudintech.net/file/manual.m3u8"
	fake := &fakeASMR18Source{
		list: func(context.Context, string, int) ([]string, bool, error) {
			return []string{page}, false, nil
		},
		fetch: func(ctx context.Context, raw string, _ asmr18.FetchOptions) (*asmr18.Work, error) {
			meta := dlsite.Metadata{Workno: "RJ000001", Title: "Manually imported"}
			if _, err := store.SaveASMR18Work(ctx, &meta, manualPage, []db.RemoteTrackInput{{RelPath: "manual.m3u8", StreamURL: manualMedia}}); err != nil {
				return nil, err
			}
			return fakeASMR18Work(raw), nil
		},
	}
	progress, err := syncNewASMR18Works(ctx, store, nil, fake, nil)
	if err != nil || len(fake.calls) != 1 || progress.Inserted != 0 || progress.Merged != 0 || progress.Tracks != 0 || progress.Skipped != 3 {
		t.Fatalf("racing import was not skipped: %+v, requests %v, error %v", progress, fake.calls, err)
	}
	detail, err := store.GetWorkDetail(ctx, "RJ000001", 1)
	if err != nil || detail.ASMR18SourceURL != manualPage || len(detail.Tracks) != 1 || detail.Tracks[0].StreamURL != manualMedia {
		t.Fatalf("lost concurrent import: %+v, %v", detail, err)
	}
}
