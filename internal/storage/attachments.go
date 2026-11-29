package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

// WorkAttachment identifies a previewable file in a work's indexed directory.
type WorkAttachment struct {
	StorageID   int64
	StorageName string
	WorkRelPath string
	RelPath     string
	ContentType string
}

// AttachmentContentType returns the browser preview MIME type, if supported.
func AttachmentContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".avif":
		return "image/avif"
	case ".mp4":
		return "video/mp4"
	default:
		return ""
	}
}

// ListWorkAttachments finds previewable media in existing indexed work paths.
// It can return partial results when a work directory cannot be read.
func ListWorkAttachments(ctx context.Context, store *db.Store, paths []db.WorkPath) ([]WorkAttachment, error) {
	var attachments []WorkAttachment
	var listErr error
	for _, workPath := range paths {
		if err := ctx.Err(); err != nil {
			return attachments, errors.Join(listErr, err)
		}
		found, err := listWorkDirectoryAttachments(ctx, store, workPath)
		attachments = append(attachments, found...)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			listErr = errors.Join(listErr, err)
		}
	}
	return attachments, listErr
}

func listWorkDirectoryAttachments(ctx context.Context, store *db.Store, workPath db.WorkPath) ([]WorkAttachment, error) {
	root, err := openAttachmentRoot(ctx, store, workPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var attachments []WorkAttachment
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		contentType := AttachmentContentType(name)
		if contentType != "" && entry.Type().IsRegular() && fs.ValidPath(name) {
			attachments = append(attachments, WorkAttachment{
				StorageID:   workPath.StorageID,
				StorageName: workPath.StorageName,
				WorkRelPath: workPath.RelPath,
				RelPath:     name,
				ContentType: contentType,
			})
		}
		return nil
	})
	if err != nil {
		return attachments, fmt.Errorf("list work attachment files: %w", err)
	}
	return attachments, nil
}

// OpenWorkAttachment opens a previewable regular file in an indexed work path.
// The caller owns the returned file and must close it.
func OpenWorkAttachment(ctx context.Context, store *db.Store, paths []db.WorkPath, attachment WorkAttachment) (*os.File, os.FileInfo, error) {
	if AttachmentContentType(attachment.RelPath) == "" {
		return nil, nil, fs.ErrNotExist
	}
	localName, err := filepath.Localize(attachment.RelPath)
	if err != nil {
		return nil, nil, fs.ErrNotExist
	}
	for _, workPath := range paths {
		if workPath.StorageID == attachment.StorageID && workPath.RelPath == attachment.WorkRelPath {
			return openAttachmentFile(ctx, store, workPath, localName)
		}
	}
	return nil, nil, fs.ErrNotExist
}

func openAttachmentFile(ctx context.Context, store *db.Store, workPath db.WorkPath, localName string) (*os.File, os.FileInfo, error) {
	root, err := openAttachmentRoot(ctx, store, workPath)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()

	// Match WalkDir, which does not index media beneath directory links.
	segments := strings.Split(localName, string(filepath.Separator))
	for index := 1; index < len(segments); index++ {
		directory, err := root.Lstat(filepath.Join(segments[:index]...))
		if err != nil {
			return nil, nil, fmt.Errorf("stat attachment directory: %w", err)
		}
		if !directory.IsDir() {
			return nil, nil, fs.ErrNotExist
		}
	}
	entry, err := root.Lstat(localName)
	if err != nil {
		return nil, nil, fmt.Errorf("stat attachment file: %w", err)
	}
	if !entry.Mode().IsRegular() {
		return nil, nil, fs.ErrNotExist
	}
	file, err := root.Open(localName)
	if err != nil {
		return nil, nil, fmt.Errorf("open attachment file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("stat open attachment file: %w", err), file.Close())
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.Join(fs.ErrNotExist, file.Close())
	}
	return file, info, nil
}

func openAttachmentRoot(ctx context.Context, store *db.Store, workPath db.WorkPath) (*os.Root, error) {
	mediaStorage, err := store.GetStorage(ctx, workPath.StorageID)
	if errors.Is(err, db.ErrNotFound) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, fmt.Errorf("look up attachment storage: %w", err)
	}
	if mediaStorage.Kind != "local" {
		return nil, fs.ErrNotExist
	}
	workRel := workPath.RelPath
	storageBasename := filepath.Base(mediaStorage.Root)
	// A storage configured as one work was indexed with its own basename.
	if workRel == storageBasename && dlsite.ExtractWorkno(storageBasename) == workPath.Workno {
		workRel = "."
	}
	localPath, err := filepath.Localize(workRel)
	if err != nil {
		return nil, fs.ErrNotExist
	}
	storageRoot, err := os.OpenRoot(mediaStorage.Root)
	if err != nil {
		return nil, fmt.Errorf("open attachment storage: %w", err)
	}
	defer storageRoot.Close()
	root, err := storageRoot.OpenRoot(localPath)
	if err != nil {
		return nil, fmt.Errorf("open indexed work directory: %w", err)
	}
	return root, nil
}
