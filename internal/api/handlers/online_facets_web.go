package handlers

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/SiIverAsh/otoha/internal/asmr18"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/web/views"
)

const (
	onlineFacetLifetime = 10 * time.Minute
	onlineFacetRetry    = 15 * time.Second
	onlineFacetTimeout  = 12 * time.Second
)

type catalogFacets struct {
	circles, vas, tags []views.CatalogFacet
	unavailable        bool
}

type onlineFacetCache struct {
	init    sync.Once
	access  chan struct{}
	key     string
	expires time.Time
	facets  catalogFacets
}

type fetchOnlineFacet func(context.Context, string) ([]views.CatalogFacet, error)

func (a *API) onlineCatalogFacets(ctx context.Context, cfg config.Config, source db.WorkSource) catalogFacets {
	cache := &a.asmrOneFacets
	key := strings.Join(append([]string{cfg.ScraperProxy, cfg.ScraperLocale}, cfg.AsmrOneBaseURLs...), "\x00")
	newFetch := func() (fetchOnlineFacet, error) {
		client, err := newCatalogASMRone(cfg)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, kind string) ([]views.CatalogFacet, error) {
			options, err := client.FetchFacetOptions(ctx, kind)
			facets := make([]views.CatalogFacet, 0, len(options))
			for _, option := range options {
				facets = append(facets, views.CatalogFacet{Name: option.Label, Value: option.Value, Count: option.Count})
			}
			return facets, err
		}, nil
	}
	if source == db.ASMR18Source {
		cache, key = &a.asmr18Facets, cfg.ScraperProxy
		newFetch = func() (fetchOnlineFacet, error) {
			client, err := asmr18.New(cfg.ScraperProxy, asmr18.DefaultInterval)
			if err != nil {
				return nil, err
			}
			return func(ctx context.Context, kind string) ([]views.CatalogFacet, error) {
				options, err := client.FetchFacetOptions(ctx, kind)
				facets := make([]views.CatalogFacet, 0, len(options))
				for _, option := range options {
					facets = append(facets, views.CatalogFacet{Name: option.Label, Value: option.Value, Count: option.Count})
				}
				return facets, err
			}, nil
		}
	}

	cache.init.Do(func() { cache.access = make(chan struct{}, 1) })
	select {
	case cache.access <- struct{}{}:
		defer func() { <-cache.access }()
	case <-ctx.Done():
		return catalogFacets{unavailable: true}
	}
	if key == cache.key && time.Now().Before(cache.expires) {
		return cache.facets
	}
	if ctx.Err() != nil {
		return catalogFacets{unavailable: true}
	}
	fetch, err := newFetch()
	facets := catalogFacets{unavailable: true}
	if err == nil {
		facetCtx, cancel := context.WithTimeout(ctx, onlineFacetTimeout)
		defer cancel()
		facets = loadCatalogFacets(facetCtx, fetch)
	}
	if ctx.Err() == nil {
		lifetime := onlineFacetLifetime
		if facets.unavailable {
			lifetime = onlineFacetRetry
			slog.WarnContext(ctx, "could not load all online catalog filters", "source", source)
		}
		cache.key, cache.expires, cache.facets = key, time.Now().Add(lifetime), facets
	}
	return facets
}

func loadCatalogFacets(ctx context.Context, fetch fetchOnlineFacet) catalogFacets {
	type result struct {
		kind    string
		entries []views.CatalogFacet
		err     error
	}
	results := make(chan result, 3)
	for _, kind := range []string{"circle", "va", "tag"} {
		go func() {
			options, err := fetch(ctx, kind)
			results <- result{kind: kind, entries: options, err: err}
		}()
	}
	var facets catalogFacets
	for range 3 {
		options := <-results
		if options.err != nil {
			facets.unavailable = true
			continue
		}
		switch options.kind {
		case "circle":
			facets.circles = options.entries
		case "va":
			facets.vas = options.entries
		case "tag":
			facets.tags = options.entries
		}
	}
	return facets
}

func localCatalogFacets(entries []db.FacetCount) []views.CatalogFacet {
	options := make([]views.CatalogFacet, 0, len(entries))
	for _, entry := range entries {
		options = append(options, views.CatalogFacet{Name: entry.Name, Value: entry.Name, Count: entry.Count})
	}
	return options
}
