package scrape

import (
	"context"

	"github.com/SiIverAsh/otoha/internal/db"
	"github.com/SiIverAsh/otoha/internal/search"
)

func repairMissingSearchDocuments(ctx context.Context, store *db.Store, index *search.Engine, worknos []string) error {
	if index == nil {
		return nil
	}
	missing, err := index.MissingWorknos(ctx, worknos)
	if err != nil {
		return err
	}
	return indexSearchDocuments(ctx, store, index, missing)
}

func indexSearchDocuments(ctx context.Context, store *db.Store, index *search.Engine, worknos []string) error {
	docs := make([]db.SearchDocument, 0, len(worknos))
	for _, workno := range worknos {
		doc, err := store.GetSearchDocument(ctx, workno)
		if err != nil {
			return err
		}
		docs = append(docs, *doc)
	}
	return index.IndexWorkBatch(docs)
}
