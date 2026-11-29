package handlers

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
	"github.com/SiIverAsh/otoha/internal/storage"
	"github.com/SiIverAsh/otoha/web/views"
)

func (a *API) drawerLocalAttachments(ctx context.Context, detail *db.WorkDetail) []views.LocalAttachment {
	attachments, err := storage.ListWorkAttachments(ctx, a.Store, detail.Paths)
	if err != nil {
		slog.Warn("list local work attachments", "workno", detail.Workno, "error", err)
	}
	var previews []views.LocalAttachment
	for _, attachment := range attachments {
		query := url.Values{
			"storage":   {strconv.FormatInt(attachment.StorageID, 10)},
			"work_path": {attachment.WorkRelPath},
			"file":      {attachment.RelPath},
		}
		previews = append(previews, views.LocalAttachment{
			RelPath:     attachment.RelPath,
			URL:         "/api/works/" + url.PathEscape(detail.Workno) + "/attachments?" + query.Encode(),
			MIMEType:    attachment.ContentType,
			StorageName: attachment.StorageName,
		})
	}
	return previews
}

// ServeWorkAttachment serves an image or MP4 from a work's indexed storage paths.
func (a *API) ServeWorkAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workno := dlsite.NormalizeWorkno(r.PathValue("workno"))
	query := r.URL.Query()
	storageID, storageErr := strconv.ParseInt(query.Get("storage"), 10, 64)
	attachment := storage.WorkAttachment{
		StorageID:   storageID,
		WorkRelPath: query.Get("work_path"),
		RelPath:     query.Get("file"),
	}
	if workno == "" || storageErr != nil || storageID <= 0 {
		http.NotFound(w, r)
		return
	}

	paths, err := a.Store.WorkPaths(ctx, workno)
	if err != nil {
		slog.Error("load attachment work paths", "workno", workno, "error", err)
		http.Error(w, "无法读取作品附件", http.StatusInternalServerError)
		return
	}
	file, info, err := storage.OpenWorkAttachment(ctx, a.Store, paths, attachment)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, db.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("open work attachment", "workno", workno, "error", err)
		http.Error(w, "无法读取作品附件", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	w.Header().Set("Content-Type", storage.AttachmentContentType(attachment.RelPath))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": info.Name()}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}
