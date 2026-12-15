package files

import (
	"context"
	"errors"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNoWritableStore is returned when the storage cannot be written by the server or cannot pin the download
// disposition; generated files are not served then.
var ErrNoWritableStore = errors.New("files: the storage cannot hold generated files")

// GeneratedPDF writes a PDF the server made (a fee receipt) to storage under the institute's prefix,
// t/<institute>/<kind>/<id>.pdf, replacing an earlier copy, and returns a 5-minute link that opens it in the browser
// as filename. The caller has already checked who may read it and recorded the read; no files row is kept because the
// PDF can be made again from the database at any time.
func (s Service) GeneratedPDF(ctx context.Context, kind, id, filename string, body []byte) (Download, error) {
	w, writable := s.Store.(storage.ObjectWriter)
	ds, pinned := s.Store.(storage.DispositionStore)
	if !writable || !pinned {
		return Download{}, ErrNoWritableStore
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Download{}, tenancy.ErrNoTenant
	}
	key := "t/" + t.ID + "/" + kind + "/" + id + ".pdf"
	if err := w.Put(ctx, key, "application/pdf", body); err != nil {
		return Download{}, err
	}
	u, err := ds.PresignGetAs(ctx, key, "application/pdf", `inline; filename="`+filename+`"`, DownloadTTL)
	if err != nil {
		return Download{}, err
	}
	return Download{URL: u, ExpiresAt: s.now().Add(DownloadTTL)}, nil
}
