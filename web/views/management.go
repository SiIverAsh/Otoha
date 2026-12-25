package views

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SiIverAsh/otoha/internal/asmrone"
	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/scrape"
)

// HistoryPages preserves listening filters independently of catalog preferences.
type HistoryPages struct {
	Count       int
	Order       string
	Sessions    bool
	Day         string
	Week        string
	LocalFilter string
}

func (pages HistoryPages) values(query CatalogQuery) url.Values {
	values := query.Values()
	if pages.Day != "" {
		values.Set("day", pages.Day)
	}
	if pages.Week != "" {
		values.Set("week", pages.Week)
	}
	if pages.Sessions {
		values.Set("history_view", "sessions")
	}
	if pages.Order != "" {
		values.Set("release_order", pages.Order)
	}
	if pages.LocalFilter != "" {
		values.Set("local_filter", pages.LocalFilter)
	}
	return values
}

func (pages HistoryPages) withoutFilter(query CatalogQuery) string {
	pages.LocalFilter = ""
	return pages.link(query, 1)
}

func (pages HistoryPages) link(query CatalogQuery, page int) string {
	query.Options.Page = page
	return "/history?" + pages.values(query).Encode()
}

func (pages HistoryPages) clearURL(query CatalogQuery, days int) string {
	values := pages.values(query)
	if days > 0 {
		values.Set("days", strconv.Itoa(days))
	}
	return "/ui/history?" + values.Encode()
}

func (pages HistoryPages) deleteURL(query CatalogQuery, entryID int64) string {
	values := pages.values(query)
	if !pages.Sessions {
		values.Set("delete_scope", "work")
	}
	return "/ui/history/" + strconv.FormatInt(entryID, 10) + "?" + values.Encode()
}

// HistoryRow pairs a history entry with the serialized state used to resume playback.
type HistoryRow struct {
	Entry      db.HistoryEntry
	ResumeJSON string
}

// SettingsPage supplies preference fields and library administration controls.
type SettingsPage struct {
	Config   config.Config
	Storages []db.Storage
	Users    []db.User
	CanAdmin bool
	Task     SettingsTask
}

// SettingsTask describes progress and the most recent ASMR18 preview.
type SettingsTask struct {
	Checkpoint            *scrape.AsmrOneSyncCheckpoint
	CheckpointUnavailable bool
	PreviewTitle          string
	PreviewWorkno         string
	PreviewJSON           string
}

func firstMirror(cfg config.Config) string {
	if len(cfg.AsmrOneBaseURLs) > 0 {
		return cfg.AsmrOneBaseURLs[0]
	}
	return ""
}

func mirrorPresets() []string {
	return asmrone.DefaultBaseURLs
}

func historyTime(unix int64) string {
	return time.Unix(unix, 0).Format("2006/1/2 15:04:05")
}

func historyDateTime(unix int64) string {
	return time.Unix(unix, 0).Format(time.RFC3339)
}

func countLabel(count int) string {
	if count == 0 {
		return "?"
	}
	return strconv.Itoa(count)
}

func storageSectionID(storage db.Storage) string {
	return "settings-storage-" + strconv.FormatInt(storage.ID, 10)
}

func accountNames(users []db.User) string {
	names := make([]string, 0, len(users))
	for _, user := range users {
		name := user.Username
		if user.MustResetPassword {
			name += "（待设密）"
		}
		names = append(names, name)
	}
	return strings.Join(names, "、")
}
