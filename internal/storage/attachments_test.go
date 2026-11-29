package storage

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SiIverAsh/otoha/internal/db"
)

func TestListWorkAttachmentsFindsSupportedMediaUnderIndexedWork(t *testing.T) {
	library := t.TempDir()
	workRel := "声音/RJ01234567"
	store, paths := indexAttachmentWork(t, library, workRel)
	for _, name := range []string{
		workRel + "/插图/表紙 #1.JPG",
		workRel + "/特典.MP4",
		workRel + "/01.wav",
		workRel + "/notes.txt",
		workRel + "/drawing.svg",
		"RJ01234568/other.png",
	} {
		writeAttachment(t, library, name)
	}
	if err := os.Mkdir(filepath.Join(library, filepath.FromSlash(workRel), "folder.png"), 0o755); err != nil {
		t.Fatal(err)
	}

	attachments, err := ListWorkAttachments(t.Context(), store, paths)
	if err != nil {
		t.Fatal(err)
	}
	want := []WorkAttachment{
		{
			StorageID: paths[0].StorageID, StorageName: "Library", WorkRelPath: workRel,
			RelPath: "插图/表紙 #1.JPG", ContentType: "image/jpeg",
		},
		{
			StorageID: paths[0].StorageID, StorageName: "Library", WorkRelPath: workRel,
			RelPath: "特典.MP4", ContentType: "video/mp4",
		},
	}
	if !reflect.DeepEqual(attachments, want) {
		t.Fatalf("attachments = %+v, want %+v", attachments, want)
	}
}

func TestOpenWorkAttachmentRequiresAnIndexedPathAndSupportedFile(t *testing.T) {
	library := t.TempDir()
	workRel := "RJ01234567"
	store, paths := indexAttachmentWork(t, library, workRel)
	for _, name := range []string{workRel + "/bonus/clip.mp4", workRel + "/text.txt", "RJ01234568/other.png"} {
		writeAttachment(t, library, name)
	}
	if err := os.Mkdir(filepath.Join(library, workRel, "folder.png"), 0o755); err != nil {
		t.Fatal(err)
	}

	storageID := paths[0].StorageID
	for _, tc := range []struct {
		name    string
		request WorkAttachment
		want    string
	}{
		{
			name:    "indexed MP4",
			request: WorkAttachment{StorageID: storageID, WorkRelPath: workRel, RelPath: "bonus/clip.mp4"},
			want:    workRel + "/bonus/clip.mp4",
		},
		{
			name:    "another work directory",
			request: WorkAttachment{StorageID: storageID, WorkRelPath: "RJ01234568", RelPath: "other.png"},
		},
		{
			name:    "another storage",
			request: WorkAttachment{StorageID: storageID + 1, WorkRelPath: workRel, RelPath: "bonus/clip.mp4"},
		},
		{
			name:    "unsupported file",
			request: WorkAttachment{StorageID: storageID, WorkRelPath: workRel, RelPath: "text.txt"},
		},
		{
			name:    "directory",
			request: WorkAttachment{StorageID: storageID, WorkRelPath: workRel, RelPath: "folder.png"},
		},
		{
			name:    "removed file",
			request: WorkAttachment{StorageID: storageID, WorkRelPath: workRel, RelPath: "removed.png"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, info, err := OpenWorkAttachment(t.Context(), store, paths, tc.request)
			if file != nil {
				defer file.Close()
			}
			if tc.want == "" {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("OpenWorkAttachment error = %v, want not found", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			bytes, err := io.ReadAll(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(bytes) != tc.want || info.Size() != int64(len(tc.want)) {
				t.Fatalf("read %q with size %d, want %q", bytes, info.Size(), tc.want)
			}
		})
	}
}

func TestWorkAttachmentsSupportsStorageConfiguredAsASingleWork(t *testing.T) {
	workRel := "RJ01234567"
	library := filepath.Join(t.TempDir(), workRel)
	store, paths := indexAttachmentWork(t, library, workRel)
	writeAttachment(t, library, "cover.png")

	attachments, err := ListWorkAttachments(t.Context(), store, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(attachments) != 1 || attachments[0].RelPath != "cover.png" {
		t.Fatalf("attachments = %+v, want only cover.png", attachments)
	}
	file, _, err := OpenWorkAttachment(t.Context(), store, paths, attachments[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkAttachmentsDoesNotFollowExternalSymlinks(t *testing.T) {
	library := t.TempDir()
	workRel := "RJ01234567"
	store, paths := indexAttachmentWork(t, library, workRel)
	writeAttachment(t, library, workRel+"/visible.png")
	writeAttachment(t, library, "RJ01234568/private.png")
	otherWork := filepath.Join(library, "RJ01234568")
	if err := os.Symlink(filepath.Join(otherWork, "private.png"), filepath.Join(library, workRel, "link.png")); err != nil {
		t.Skipf("cannot create a symlink for this test: %v", err)
	}
	if err := os.Symlink(otherWork, filepath.Join(library, workRel, "link-dir")); err != nil {
		t.Skipf("cannot create a symlink for this test: %v", err)
	}

	attachments, err := ListWorkAttachments(t.Context(), store, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(attachments) != 1 || attachments[0].RelPath != "visible.png" {
		t.Fatalf("attachments = %+v, want only visible.png", attachments)
	}
	for _, name := range []string{"link.png", "link-dir/private.png"} {
		t.Run(name, func(t *testing.T) {
			file, _, err := OpenWorkAttachment(t.Context(), store, paths, WorkAttachment{
				StorageID: paths[0].StorageID, WorkRelPath: workRel, RelPath: name,
			})
			if file != nil {
				defer file.Close()
			}
			if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("OpenWorkAttachment error = %v, want not found", err)
			}
		})
	}
}

func indexAttachmentWork(t *testing.T, root, workRel string) (*db.Store, []db.WorkPath) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	mediaStorage, err := store.UpsertStorage(t.Context(), "local", "Library", root, "")
	if err != nil {
		t.Fatal(err)
	}
	const workno = "RJ01234567"
	if err := store.UpsertScannedWork(t.Context(), mediaStorage.ID, workno, "Audio work", workRel, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	detail, err := store.GetWorkDetail(t.Context(), workno, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Paths) != 1 {
		t.Fatalf("indexed work paths = %+v, want one path", detail.Paths)
	}
	return store, detail.Paths
}

func writeAttachment(t *testing.T, root, rel string) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(rel), 0o600); err != nil {
		t.Fatal(err)
	}
}
