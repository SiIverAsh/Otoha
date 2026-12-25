package asmrone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/SiIverAsh/otoha/internal/dlsite"
)

var (
	circleArchiveID = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	actorArchiveID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// FollowPage identifies the source archive so later checks can reuse its
// ID even if the creator is renamed.
type FollowPage struct {
	Archive string
	Works   []*dlsite.Metadata
	HasNext bool
}

// FollowedWorks reads an archive in addition order, including translations.
// Only the first check resolves a displayed credit to a source identifier.
func (c *Client) FollowedWorks(ctx context.Context, kind, name, archive string, page int) (FollowPage, error) {
	if (kind != "circle" && kind != "va") || strings.TrimSpace(name) == "" || page < 1 {
		return FollowPage{}, errors.New("invalid ASMR.one follow query")
	}
	endpoint := "/api/" + kind + "s/"
	if archive == "" {
		id, err := c.resolveFollow(ctx, endpoint, name)
		if err != nil {
			return FollowPage{}, err
		}
		archive = id
	}
	if (kind == "circle" && !circleArchiveID.MatchString(archive)) ||
		(kind == "va" && !actorArchiveID.MatchString(archive)) {
		return FollowPage{}, errors.New("invalid ASMR.one archive ID")
	}
	suffix := endpoint + archive + "/works?order=create_date&sort=desc&page=" + strconv.Itoa(page) +
		"&pageSize=30&includeTranslationWorks=true"
	raw, err := readFollowJSON[worksPageResponse](ctx, c, suffix)
	if err != nil {
		return FollowPage{}, err
	}
	p := raw.Pagination
	if raw.Works == nil || p.CurrentPage != page || p.PageSize < 1 || p.TotalCount < 0 {
		return FollowPage{}, errors.New("invalid ASMR.one follow archive pagination")
	}
	result := FollowPage{Archive: archive, HasNext: page*p.PageSize < p.TotalCount}
	for i := range raw.Works {
		entry := &raw.Works[i]
		if !entry.followCredit(kind, archive) || strings.TrimSpace(entry.Title) == "" {
			continue
		}
		workno := dlsite.NormalizeWorkno(entry.SourceID)
		if workno == "" && entry.ID > 0 {
			workno = dlsite.WorknoFromKikoeruID(entry.ID)
		}
		if !dlsite.IsValidWorkno(workno) {
			continue
		}
		work := c.toMetadata(entry, workno)
		// Only an explicit all-ages rating can surface a general notice.
		if work.AgeCategory == dlsite.AgeGeneral {
			category := strings.ToLower(strings.TrimSpace(entry.AgeCategoryString))
			if entry.Nsfw || (category != "general" && category != "all_ages") {
				work.AgeCategory = dlsite.AgeUnknown
			}
		}
		result.Works = append(result.Works, work)
	}
	return result, nil
}

func (entry *workInfoResponse) followCredit(kind, archive string) bool {
	if kind == "circle" {
		return entry.Circle != nil && strconv.Itoa(entry.Circle.ID) == archive
	}
	for _, actor := range entry.VAs {
		if actor.ID == archive {
			return true
		}
	}
	return false
}

func (c *Client) resolveFollow(ctx context.Context, endpoint, name string) (string, error) {
	type credit struct {
		ID   json.RawMessage `json:"id"`
		Name string          `json:"name"`
	}
	credits, err := readFollowJSON[[]credit](ctx, c, endpoint)
	if err != nil {
		return "", err
	}
	var archive string
	for _, entry := range credits {
		if !strings.EqualFold(strings.TrimSpace(entry.Name), name) {
			continue
		}
		// Circles use numeric IDs and cast members use UUID strings.
		id := strings.Trim(string(entry.ID), `"`)
		if id == "" || id == "null" || (archive != "" && archive != id) {
			return "", errors.New("ambiguous ASMR.one follow credit")
		}
		archive = id
	}
	if archive == "" {
		return "", errors.New("ASMR.one follow credit unavailable")
	}
	return archive, nil
}

func readFollowJSON[T any](ctx context.Context, c *Client, suffix string) (T, error) {
	var zero T
	var lastErr error
	for _, base := range c.orderedMirrors() {
		attempt, cancel := c.mirrorContext(ctx)
		body, err := c.getRawJSON(attempt, base+suffix)
		cancel()
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		var decoded T
		if err == nil {
			err = json.Unmarshal(body, &decoded)
		}
		if err == nil {
			c.recordMirrorSuccess(base)
			return decoded, nil
		}
		lastErr = err
	}
	return zero, fmt.Errorf("fetch ASMR.one follow archive: %w", lastErr)
}
