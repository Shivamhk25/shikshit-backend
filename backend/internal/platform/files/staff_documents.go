package files

// Staff documents (STF-02): a staff member's own ID proof, degree certificate, experience letter and the like. Same flow
// and checks as student documents (signed PUT link, confirm, real bytes checked, PDF always an attachment), with these
// differences (CTO defaults, A-39):
//   - at most 5 MB (MaxStaffDocumentSize);
//   - a document has a title only, no school-defined kind;
//   - object keys are per institute and per user: t/<institute>/staff_document/<user>/<file>;
//   - whose documents are read or changed is the userID argument: the API passes the signed-in account for /me and the
//     path's user for the admin read. Every list and download is audited.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// MaxStaffDocumentSize is 5 MB (CTO default A-39): a phone photo or a short scan of a certificate.
const MaxStaffDocumentSize = 5 << 20

// StaffDocumentPurpose is the purpose of a document a staff member keeps.
var StaffDocumentPurpose = Purpose{Types: []string{"application/pdf", "image/jpeg", "image/png"}, MaxSize: MaxStaffDocumentSize}

var (
	// ErrStaffDocumentNotAllowed is returned for a type or size staff documents do not accept; shown to the user.
	ErrStaffDocumentNotAllowed = errors.New("Upload a PDF, JPEG or PNG file of at most 5 MB.")
	// ErrBadStaffDocument is returned when the uploaded bytes are not what was asked for, or nothing was uploaded.
	ErrBadStaffDocument = errors.New("The upload did not arrive, or it is not a PDF, JPEG or PNG file of at most 5 MB. Try again.")
)

// StaffDocument is one of a staff member's documents.
type StaffDocument struct {
	ID          string
	UserID      string
	Title       string
	ContentType string
	SizeBytes   int64
	UploadedAt  time.Time
	UploadedBy  string // the uploader's name; empty when the account is gone
}

func userExists(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	if _, err := uuid.Parse(id); err != nil {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND deleted_at IS NULL)`, id).Scan(&ok)
	return ok, err
}

// BeginStaffDocument records a pending upload for userID's documents and returns the signed link.
func (s Service) BeginStaffDocument(ctx context.Context, a audit.Actor, userID, contentType string, size int64) (Upload, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Upload{}, tenancy.ErrNoTenant
	}
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	if !StaffDocumentPurpose.allows(contentType, size) {
		return Upload{}, ErrStaffDocumentNotAllowed
	}
	id := uuid.NewString()
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := userExists(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO files (id, tenant_id, purpose, subject_id, object_key, content_type, size_bytes, created_by)
			VALUES ($1::uuid, $2::uuid, 'staff_document', $3::uuid, $4, $5, $6, NULLIF($7, '')::uuid)`,
			id, t.ID, userID, staffDocumentKey(t.ID, userID, id), contentType, size, a.UserID)
		return err
	})
	if err != nil {
		return Upload{}, err
	}
	u, headers, err := s.Store.PresignPut(ctx, staffDocumentKey(t.ID, userID, id), contentType, UploadTTL)
	if err != nil {
		return Upload{}, err
	}
	return Upload{FileID: id, URL: u, Headers: headers, ExpiresAt: s.now().Add(UploadTTL)}, nil
}

func staffDocumentKey(tenantID, userID, fileID string) string {
	return "t/" + tenantID + "/staff_document/" + userID + "/" + fileID
}

const staffDocumentColumns = `d.id::text, d.user_id::text, d.title, f.content_type, f.size_bytes, d.uploaded_at, COALESCE(uu.display_name, '')`

const staffDocumentFrom = ` FROM staff_documents d
	JOIN files f ON f.tenant_id = d.tenant_id AND f.id = d.file_id AND f.status = 'ready'
	LEFT JOIN users uu ON uu.id = d.uploaded_by`

func scanStaffDocument(row pgx.Row) (StaffDocument, error) {
	var d StaffDocument
	err := row.Scan(&d.ID, &d.UserID, &d.Title, &d.ContentType, &d.SizeBytes, &d.UploadedAt, &d.UploadedBy)
	return d, err
}

// AddStaffDocument checks the uploaded bytes and, if they pass, keeps the file as one of userID's documents. Only the
// account that started the upload, for the same user, within the upload window, may confirm it. A wrong title leaves
// the upload pending; a file that fails the byte checks is marked rejected and removed from storage.
func (s Service) AddStaffDocument(ctx context.Context, a audit.Actor, userID, fileID, title string) (StaffDocument, error) {
	title = strings.TrimSpace(title)
	if n := utf8.RuneCountInString(title); n < 1 || n > 120 {
		return StaffDocument{}, crud.FieldErrors{{Field: "title", Code: "invalid", Message: "Give the document a title of up to 120 characters."}}
	}
	if _, err := uuid.Parse(fileID); err != nil {
		return StaffDocument{}, ErrNotFound
	}
	var (
		key, declared string
		rejected      bool
		out           StaffDocument
	)
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := userExists(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		err = tx.QueryRow(ctx, `SELECT object_key, content_type FROM files
			WHERE id = $1::uuid AND purpose = 'staff_document' AND subject_id = $2::uuid AND status = 'pending'
			  AND created_by IS NOT DISTINCT FROM NULLIF($3, '')::uuid AND created_at > $4 FOR UPDATE`,
			fileID, userID, a.UserID, s.now().Add(-UploadTTL-time.Minute)).Scan(&key, &declared)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		size, head, herr := s.Store.Head(ctx, key, 512)
		if herr != nil && !errors.Is(herr, storage.ErrNotFound) {
			return herr
		}
		if herr != nil || sniffDocument(head) != declared || !StaffDocumentPurpose.allows(declared, size) {
			rejected = true
			_, err := tx.Exec(ctx, `UPDATE files SET status = 'rejected' WHERE id = $1::uuid`, fileID)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE files SET status = 'ready', size_bytes = $2, ready_at = now() WHERE id = $1::uuid`, fileID, size); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO staff_documents (tenant_id, user_id, title, file_id, uploaded_by)
			VALUES (app_current_tenant(), $1::uuid, $2, $3::uuid, NULLIF($4, '')::uuid) RETURNING id::text`,
			userID, title, fileID, a.UserID).Scan(&id); err != nil {
			return err
		}
		if out, err = scanStaffDocument(tx.QueryRow(ctx, `SELECT `+staffDocumentColumns+staffDocumentFrom+` WHERE d.id = $1::uuid`, id)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "staff_documents.upload", ResourceType: "staff_document", ResourceID: id,
			After: map[string]string{"userId": userID, "fileId": fileID}})
	})
	if err != nil {
		return StaffDocument{}, err
	}
	if rejected {
		_ = s.Store.Remove(ctx, key)
		return StaffDocument{}, ErrBadStaffDocument
	}
	return out, nil
}

// ListStaffDocuments returns userID's documents, newest first, and records the read.
func (s Service) ListStaffDocuments(ctx context.Context, a audit.Actor, userID string) ([]StaffDocument, error) {
	out := []StaffDocument{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := userExists(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		rows, err := tx.Query(ctx, `SELECT `+staffDocumentColumns+staffDocumentFrom+` WHERE d.user_id = $1::uuid AND d.deleted_at IS NULL ORDER BY d.uploaded_at DESC, d.id`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanStaffDocument(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "staff_documents.list", ResourceType: "user", ResourceID: userID})
	})
	return out, err
}

// StaffDocumentLink returns a 5-minute link to one of userID's documents and records the download. A document of
// anyone else answers ErrNotFound.
func (s Service) StaffDocumentLink(ctx context.Context, a audit.Actor, userID, documentID string) (DocumentDownload, error) {
	ds, ok := s.Store.(storage.DispositionStore)
	if !ok {
		return DocumentDownload{}, ErrNoDispositionStore
	}
	if _, err := uuid.Parse(userID); err != nil {
		return DocumentDownload{}, ErrNotFound
	}
	if _, err := uuid.Parse(documentID); err != nil {
		return DocumentDownload{}, ErrNotFound
	}
	var key, contentType string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT f.object_key, f.content_type FROM staff_documents d
			JOIN files f ON f.tenant_id = d.tenant_id AND f.id = d.file_id AND f.status = 'ready'
			JOIN users u ON u.tenant_id = d.tenant_id AND u.id = d.user_id AND u.deleted_at IS NULL
			WHERE d.id = $1::uuid AND d.user_id = $2::uuid AND d.deleted_at IS NULL`, documentID, userID).Scan(&key, &contentType)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "staff_documents.download", ResourceType: "staff_document", ResourceID: documentID,
			After: map[string]string{"userId": userID}})
	})
	if err != nil {
		return DocumentDownload{}, err
	}
	disposition := DocumentDisposition(contentType, "")
	u, err := ds.PresignGetAs(ctx, key, contentType, disposition, DownloadTTL)
	if err != nil {
		return DocumentDownload{}, err
	}
	return DocumentDownload{URL: u, ContentType: contentType, Disposition: strings.SplitN(disposition, ";", 2)[0], ExpiresAt: s.now().Add(DownloadTTL)}, nil
}

// DeleteStaffDocument removes one of userID's documents: the row is kept as history (soft delete) and the file is
// removed from storage. A document of anyone else answers ErrNotFound.
func (s Service) DeleteStaffDocument(ctx context.Context, a audit.Actor, userID, documentID string) error {
	if _, err := uuid.Parse(userID); err != nil {
		return ErrNotFound
	}
	if _, err := uuid.Parse(documentID); err != nil {
		return ErrNotFound
	}
	var key string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var fileID string
		err := tx.QueryRow(ctx, `SELECT d.file_id::text, f.object_key FROM staff_documents d
			JOIN files f ON f.tenant_id = d.tenant_id AND f.id = d.file_id
			WHERE d.id = $1::uuid AND d.user_id = $2::uuid AND d.deleted_at IS NULL FOR UPDATE OF d`, documentID, userID).Scan(&fileID, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE staff_documents SET deleted_at = now(), deleted_by = NULLIF($2, '')::uuid WHERE id = $1::uuid`, documentID, a.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE files SET status = 'deleted', deleted_at = now() WHERE id = $1::uuid`, fileID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "staff_documents.delete", ResourceType: "staff_document", ResourceID: documentID,
			Before: map[string]string{"userId": userID, "fileId": fileID}})
	})
	if err != nil {
		return err
	}
	_ = s.Store.Remove(ctx, key) // the row is already retired; a leftover object is private and its name unguessable
	return nil
}
