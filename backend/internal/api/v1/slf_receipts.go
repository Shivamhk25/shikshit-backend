package apiv1

// Parent receipts (SLF-07): written by hand. The middleware checks slf.fee_dues.view and the Fees module (403 / 404);
// which receipt the account may open is decided by the fee service (stuscope.SelfOrChildOfAccount), and a receipt of
// any other student answers 404. The PDF is the one staff get from /payments/{paymentId}/receipt.pdf.

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
)

// GeneratedFileService stores a PDF the server made and signs a short link to it (files.Service satisfies it). The
// file service given to WithFiles is used when it has this method; otherwise receipt links answer 503.
type GeneratedFileService interface {
	GeneratedPDF(ctx context.Context, kind, id, filename string, body []byte) (files.Download, error)
}

func (f feeFail) VisitGetMyFeeReceiptPdfResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetMyFeeReceiptLinkResponse(w http.ResponseWriter) error { return f.write(w) }

var storageUnavailable = feeFail(problemBody(http.StatusServiceUnavailable, "storage_unavailable", "File storage is not set up for this school yet."))

// myReceiptPDF reads a receipt of the signed-in account's child (audited) and draws it.
func (h *Handler) myReceiptPDF(ctx context.Context, receiptID string) ([]byte, string, string, *feeFail, error) {
	if h.feeCollection == nil {
		return nil, "", "", nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return nil, "", "", &unauthenticatedFee, nil
	}
	r, err := h.feeCollection.AccountReceipt(ctx, actorFrom(ctx), uid, receiptID)
	if f, ok := failCollection(err); ok {
		return nil, "", "", &f, nil
	}
	if err != nil {
		return nil, "", "", nil, err
	}
	data, name, fail, err := renderReceipt(r)
	return data, name, r.ID, fail, err
}

// GetMyFeeReceiptPdf implements GET /me/fee-receipts/{receiptId}/receipt.pdf.
func (h *Handler) GetMyFeeReceiptPdf(ctx context.Context, req gen.GetMyFeeReceiptPdfRequestObject) (gen.GetMyFeeReceiptPdfResponseObject, error) {
	data, name, _, fail, err := h.myReceiptPDF(ctx, req.ReceiptId.String())
	if fail != nil {
		return *fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetMyFeeReceiptPdf200ApplicationpdfResponse{Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetMyFeeReceiptPdf200ResponseHeaders{ContentDisposition: `attachment; filename="` + name + `"`}}, nil
}

// GetMyFeeReceiptLink implements GET /me/fee-receipts/{receiptId}/link: the same PDF, written to file storage, with a
// 5-minute signed link the phone opens in the browser.
func (h *Handler) GetMyFeeReceiptLink(ctx context.Context, req gen.GetMyFeeReceiptLinkRequestObject) (gen.GetMyFeeReceiptLinkResponseObject, error) {
	store, ok := h.files.(GeneratedFileService)
	if !ok {
		return storageUnavailable, nil
	}
	data, name, id, fail, err := h.myReceiptPDF(ctx, req.ReceiptId.String())
	if fail != nil {
		return *fail, nil
	}
	if err != nil {
		return nil, err
	}
	d, err := store.GeneratedPDF(ctx, "fee_receipt", id, name, data)
	if errors.Is(err, files.ErrNoWritableStore) {
		return storageUnavailable, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetMyFeeReceiptLink200JSONResponse{Url: d.URL, ExpiresAt: d.ExpiresAt}, nil
}
