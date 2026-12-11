package apiv1_test

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// eicarLike stands in for a virus: the fake scanner flags any file that contains it.
var eicarLike = []byte("EICAR-STANDARD-ANTIVIRUS-TEST-FILE")

func flagEicar(s usersStack) {
	s.scan.verdict = func(b []byte) (string, error) {
		if bytes.Contains(b, eicarLike) {
			return "Eicar-Test-Signature", nil
		}
		return "", nil
	}
}

func fileStatus(t *testing.T, s usersStack, id string) string {
	t.Helper()
	var st string
	if err := s.adm.QueryRow(bg, `SELECT status FROM files WHERE id = $1::uuid`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAnInfectedDocumentIsRejectedRemovedAndAudited(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	st := s.student(t, "alpha", "A-1")
	flagEicar(s)

	infected := append(append([]byte{}, pdfBytes...), eicarLike...)
	up := s.beginDoc(t, admin, st, "application/pdf", len(infected))
	key := s.store.put(t, up.UploadURL, infected)
	rec := s.do(http.MethodPost, alphaHost, "/students/"+st+"/documents", admin, `{"fileId":"`+up.FileID+`","documentType":"other","title":"x"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad_upload") {
		t.Fatalf("infected = %d %s", rec.Code, rec.Body)
	}
	if got := fileStatus(t, s, up.FileID); got != "rejected" {
		t.Errorf("status = %s, want rejected", got)
	}
	if _, ok := s.store.objects[key]; ok {
		t.Error("an infected upload must be removed from storage")
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'files.infected' AND resource_id = $1 AND after->>'signature' = 'Eicar-Test-Signature'`, up.FileID).Scan(&n); err != nil || n != 1 {
		t.Errorf("audit rows = %d (%v), want 1", n, err)
	}
	if list := decode[docListOut](t, s.do(http.MethodGet, alphaHost, "/students/"+st+"/documents", admin, "")).Items; len(list) != 0 {
		t.Errorf("an infected document is listed: %+v", list)
	}

	// a clean file still goes through, and was scanned
	before := s.scan.scanned
	s.uploadDoc(t, admin, st, "application/pdf", pdfBytes, "other", "clean")
	if s.scan.scanned != before+1 {
		t.Errorf("scanned = %d, want %d", s.scan.scanned, before+1)
	}
}

func TestAnInfectedPhotoIsRejectedAndTheOldPhotoStays(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	st := s.student(t, "alpha", "A-1")
	flagEicar(s)

	good := s.beginPhoto(t, alphaHost, admin, st, `{"contentType":"image/jpeg","sizeBytes":`+strconv.Itoa(len(jpeg))+`}`)
	s.store.put(t, good.UploadURL, jpeg)
	want(t, s.do(http.MethodPut, alphaHost, "/students/"+st+"/photo", admin, `{"fileId":"`+good.FileID+`"}`), http.StatusNoContent, "")

	bad := append(append([]byte{}, jpeg...), eicarLike...)
	up := s.beginPhoto(t, alphaHost, admin, st, `{"contentType":"image/jpeg","sizeBytes":`+strconv.Itoa(len(bad))+`}`)
	s.store.put(t, up.UploadURL, bad)
	rec := s.do(http.MethodPut, alphaHost, "/students/"+st+"/photo", admin, `{"fileId":"`+up.FileID+`"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("infected photo = %d %s", rec.Code, rec.Body)
	}
	if got := fileStatus(t, s, up.FileID); got != "rejected" {
		t.Errorf("new photo status = %s, want rejected", got)
	}
	if got := fileStatus(t, s, good.FileID); got != "ready" {
		t.Errorf("old photo status = %s, want ready (an infected replacement must not retire it)", got)
	}
}

func TestAScanThatCannotRunLeavesTheUploadPendingForARetry(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	st := s.student(t, "alpha", "A-1")
	s.scan.verdict = func([]byte) (string, error) { return "", errors.New("clamd down") }

	up := s.beginDoc(t, admin, st, "application/pdf", len(pdfBytes))
	key := s.store.put(t, up.UploadURL, pdfBytes)
	rec := s.do(http.MethodPost, alphaHost, "/students/"+st+"/documents", admin, `{"fileId":"`+up.FileID+`","documentType":"other","title":"x"}`)
	if rec.Code < 500 {
		t.Fatalf("scan outage = %d %s, want a server error (nothing accepted unscanned)", rec.Code, rec.Body)
	}
	if got := fileStatus(t, s, up.FileID); got != "pending" {
		t.Errorf("status = %s, want pending", got)
	}
	if _, ok := s.store.objects[key]; !ok {
		t.Error("the object must stay for the retry")
	}

	s.scan.verdict = nil // the daemon is back
	want(t, s.do(http.MethodPost, alphaHost, "/students/"+st+"/documents", admin, `{"fileId":"`+up.FileID+`","documentType":"other","title":"x"}`), http.StatusCreated, "")
}
