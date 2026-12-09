package asmrone

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// FacetOption identifies a source filter by its original name and display label.
type FacetOption struct {
	Value string
	Label string
	Count int
}

type facetOptionResponse struct {
	Name  string               `json:"name"`
	Count int                  `json:"count"`
	I18n  map[string]tagI18nDT `json:"i18n"`
}

// FetchFacetOptions lists the circle, va, or tag options from ASMR.one.
func (c *Client) FetchFacetOptions(ctx context.Context, kind string) ([]FacetOption, error) {
	var endpoint string
	switch kind {
	case "circle":
		endpoint = "/api/circles/"
	case "va":
		endpoint = "/api/vas/"
	case "tag":
		endpoint = "/api/tags/"
	default:
		return nil, fmt.Errorf("asmrone: unsupported facet %q", kind)
	}

	var lastErr error
	for _, base := range c.orderedMirrors() {
		mirrorCtx, cancel := c.mirrorContext(ctx)
		body, err := c.getRawJSON(mirrorCtx, base+endpoint)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			continue
		}
		options, err := decodeFacetOptions(body, i18nKey(c.opts.Locale))
		if err == nil {
			c.recordMirrorSuccess(base)
			return options, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("asmrone: load %s options across mirrors: %w", kind, lastErr)
}

func decodeFacetOptions(body []byte, locale string) ([]FacetOption, error) {
	var items []facetOptionResponse
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("decode facet options: %w", err)
	}
	if items == nil {
		return nil, fmt.Errorf("expected a list of facet options")
	}

	options := make([]FacetOption, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		value := strings.TrimSpace(item.Name)
		if value == "" || strings.EqualFold(value, "N/A") {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		label := strings.TrimSpace(item.I18n[locale].Name)
		if label == "" {
			label = value
		}
		options = append(options, FacetOption{Value: value, Label: label, Count: item.Count})
	}
	if len(items) > 0 && len(options) == 0 {
		return nil, fmt.Errorf("facet options lack usable names")
	}
	return options, nil
}
