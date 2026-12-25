package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/web/views"
)

const (
	cachedCatalogLimit = 12
	memberConcurrency  = 3
)

type catalogPageCache struct {
	mu    sync.Mutex
	pages []catalogPage
}

type catalogPage struct {
	key     string
	created time.Time
	works   []db.Work
	failed  []string
	hasNext bool
	count   int
}

func (c *catalogPageCache) get(key string) (catalogPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, page := range c.pages {
		if page.key == key && time.Since(page.created) < onlineFacetLifetime {
			c.pages = append(slices.Delete(c.pages, i, i+1), page)
			page.works = slices.Clone(page.works)
			return page, true
		}
	}
	return catalogPage{}, false
}

func (c *catalogPageCache) put(page catalogPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages = slices.DeleteFunc(c.pages, func(p catalogPage) bool { return p.key == page.key })
	if len(c.pages) >= cachedCatalogLimit {
		c.pages = slices.Delete(c.pages, 0, 1)
	}
	page.works = slices.Clone(page.works)
	c.pages = append(c.pages, page)
}

func (a *API) catalogPage(r *http.Request, cfg config.Config, data *views.CatalogData) error {
	ctx := r.Context()
	query := data.Query
	key := fmt.Sprintf("%d:%s:%s:%s:%s", UserFromContext(ctx).ID, cfg.ScraperLocale,
		cfg.ScraperProxy, strings.Join(cfg.AsmrOneBaseURLs, ","), query.URL("/"))
	policy := r.Header.Get("X-Otoha-Catalog")
	var prev catalogPage
	var cached bool
	if policy == "reuse" || policy == "retry" {
		prev, cached = a.catalogPages.get(key)
	}
	if cached {
		data.Works, data.FailedWorks = prev.works, prev.failed
		data.OnlineHasNext, data.OnlinePageCount = prev.hasNext, prev.count
		if policy == "reuse" || len(prev.failed) == 0 {
			return a.addCatalogProgress(ctx, data)
		}
		if query.SeriesID != "" {
			data.OnlineError = fetchSeriesCatalog(ctx, cfg, data, prev.failed) != nil
		} else {
			verifyMembers(ctx, cfg, data, prev.failed)
		}
	} else if query.SeriesID != "" {
		data.OnlineError = fetchSeriesCatalog(ctx, cfg, data, nil) != nil
	} else {
		fetchOnlinePage(ctx, cfg, data)
		if query.Options.Source == db.ASMR18Source && needsVerification(query) && !data.OnlineError {
			verifyMembers(ctx, cfg, data, nil)
		}
	}
	if !data.OnlineError && ctx.Err() == nil && policy != "private" && r.URL.Path == "/" {
		a.catalogPages.put(catalogPage{
			key: key, created: time.Now(), works: data.Works, failed: data.FailedWorks,
			hasNext: data.OnlineHasNext, count: data.OnlinePageCount,
		})
	}
	return a.addCatalogProgress(ctx, data)
}

func needsVerification(query views.CatalogQuery) bool {
	opts := query.Options
	return opts.Circle != "" && (opts.Tag != "" || opts.VA != "") ||
		opts.VA != "" && opts.Tag != ""
}

type memberLookup func(context.Context, string) (*dlsite.Metadata, error)

// Keep the original slots between attempts. Unverified works are removed
// before rendering, and only failed lookups are retried.
func verifyMembers(ctx context.Context, cfg config.Config, data *views.CatalogData, failed []string) {
	client, err := newCatalogASMR18(cfg)
	if err != nil {
		data.OnlineError = true
		return
	}
	ctx, cancel := context.WithTimeout(ctx, onlineCatalogTimeout)
	defer cancel()
	data.FailedWorks = filterMembers(ctx, data, failed, client.FetchCredits)
}

func filterMembers(ctx context.Context, data *views.CatalogData, failed []string, lookup memberLookup) []string {
	jobs := make(chan int, len(data.Works))
	for index, work := range data.Works {
		if failed == nil || slices.Contains(failed, work.Workno) {
			jobs <- index
		}
	}
	close(jobs)
	failures := make([]bool, len(data.Works))
	var wg sync.WaitGroup
	for range min(len(data.Works), memberConcurrency) {
		wg.Go(func() {
			for index := range jobs {
				card := &data.Works[index]
				ref := card.SourceURL
				if data.Query.Options.Source == db.ASMRoneSource {
					ref = card.Workno
				}
				credits, err := lookup(ctx, ref)
				if errors.Is(err, dlsite.ErrWorkNotFound) {
					*card = db.Work{}
					continue
				}
				if err != nil {
					failures[index] = true
					continue
				}
				if !matchesCredits(data, credits) || (data.Query.SeriesID != "" && !seriesMemberVisible(data.Query, credits)) {
					*card = db.Work{}
					continue
				}
				cover := card.CoverURL
				*card = catalogWork(*credits)
				if cover != "" {
					card.CoverURL = cover
				}
			}
		})
	}
	wg.Wait()
	var missing []string
	for index, card := range data.Works {
		if failures[index] {
			missing = append(missing, card.Workno)
		}
	}
	return missing
}

func matchesCredits(data *views.CatalogData, metadata *dlsite.Metadata) bool {
	matches := func(value string, labels []string, options []views.CatalogFacet) bool {
		if value == "" {
			return true
		}
		for _, option := range options {
			if value == option.Value {
				return slices.Contains(labels, option.Name)
			}
		}
		return slices.Contains(labels, value)
	}
	query := data.Query
	if query.SeriesID == "" && query.Options.Source == db.ASMR18Source {
		// The anchor facet comes directly from the archive. Its translated
		// label may differ from the credits on the work page.
		if query.Options.Circle != "" {
			query.Options.Circle = ""
		} else if query.Options.Tag != "" {
			query.Options.Tag, query.ExtraTags = "", nil
		}
	}
	if !matches(query.Options.Circle, strings.Split(metadata.CircleName, " / "), data.Circles) ||
		!matches(query.Options.VA, metadata.VAs, data.VAs) ||
		!matches(query.Options.Tag, metadata.Tags, data.Tags) {
		return false
	}
	for _, tag := range query.ExtraTags {
		if !matches(tag, metadata.Tags, data.Tags) {
			return false
		}
	}
	return true
}
