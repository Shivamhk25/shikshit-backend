package apiv1_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// appExec runs one statement as the runtime role (shikshit_app, row-level security on, no table ownership) inside a
// tenant-bound transaction like an API request, and rolls back. It returns the SQLSTATE ("" when the statement worked).
func (s accessStack) appExec(t *testing.T, sql string, args ...any) string {
	t.Helper()
	tx, err := s.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if _, err := tx.Exec(bg, "SELECT set_config('app.tenant_id', $1, true), set_config('app.actor_tier', 'tenant', true)", s.tenantID); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(bg, sql, args...)
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return ""
}

type entranceResult struct {
	RegistrationID, ApplicantName, Outcome string
	RollNumber, CorrectionCount            int
	Absent                                 *bool
	Marks                                  *float64
	Rank                                   *int
	Qualified                              bool
}

type entranceResultPage struct {
	Items []entranceResult
	Page  struct{ Total int }
}

type entranceSheet struct {
	Published                                            bool
	MaxMarks                                             int
	PassingMarks                                         float64
	Candidates, Pending, Absent, Qualified, NotQualified int
}

// TestEntranceExamResultsFollowPermissionsAndRules (EXM-04): marks or absence are saved for registered candidates in
// one all-or-none batch; equal marks share a rank and absent candidates have none; a candidate qualifies at the passing
// marks; publishing needs a result for every candidate and freezes the results and the passing marks; after that only
// a correction with a reason changes a result and the database refuses any other write. The Registrar enters results
// but cannot publish or correct; the Teacher, Accountant, Parent and Student have no access; another institute's rows
// are out of reach; the audit trail holds no name, marks or reason.
func TestEntranceExamResultsFollowPermissionsAndRules(t *testing.T) {
	s := newAccessStack(t)
	boss, principal, registrar := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"2027","name":"2027-28","startDate":"2027-04-01","endDate":"2028-03-31"}`)
	class := mk("/classes", `{"code":"I","name":"Class 1","displayOrder":1}`)
	exam, other := mk("/entrance-exams", entranceExamBody(year, "")), mk("/entrance-exams", entranceExamBody(year, ""))
	names := []string{"Asha", "Bina", "Chetan", "Dev", "Esha", "Farah", "Gita"}
	reg := map[string]string{} // first name -> registration id of the candidate
	for _, n := range names {
		app := mk("/student-registrations", fmt.Sprintf(`{"appliedOn":"2026-05-01","firstName":%q,"lastName":"Rao","dateOfBirth":"2021-06-01","guardianName":"Meera Rao","guardianPhone":"9876543210","classId":%q,"yearId":%q}`, n, class, year))
		exm := exam
		if n == "Gita" {
			exm = other
		}
		rec := s.call("POST", "/entrance-exam-registrations", boss, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":[%q]}`, exm, app))
		if rec.Code != http.StatusOK {
			t.Fatalf("register %s = %d %s", n, rec.Code, rec.Body)
		}
		reg[n] = decode[entranceRegBatch](t, rec).Items[0].ID
	}
	// Farah is withdrawn: not a candidate any more (A-35 b, c)
	if r := s.call("POST", "/entrance-exam-registrations/"+reg["Farah"]+"/withdraw", boss, ""); r.Code != http.StatusOK {
		t.Fatalf("withdraw = %d", r.Code)
	}
	save := func(tok, examID, items string) (int, string) {
		rec := s.call("PUT", "/entrance-exam-results", tok, fmt.Sprintf(`{"entranceExamId":%q,"items":[%s]}`, examID, items))
		return rec.Code, rec.Body.String()
	}
	entry := func(n string, marks string) string { // marks "" means absent
		if marks == "" {
			return fmt.Sprintf(`{"registrationId":%q,"absent":true}`, reg[n])
		}
		return fmt.Sprintf(`{"registrationId":%q,"absent":false,"marks":%s}`, reg[n], marks)
	}
	list := func(tok, query string) entranceResultPage {
		t.Helper()
		rec := s.call("GET", "/entrance-exam-results?entranceExamId="+exam+query, tok, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, rec.Code, rec.Body)
		}
		return decode[entranceResultPage](t, rec)
	}
	byName := func(p entranceResultPage) map[string]entranceResult {
		m := map[string]entranceResult{}
		for _, it := range p.Items {
			m[strings.Fields(it.ApplicantName)[0]] = it
		}
		return m
	}
	sheet := func(tok, examID string) entranceSheet {
		t.Helper()
		rec := s.call("GET", "/entrance-exam-result-sheets/"+examID, tok, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("sheet = %d %s", rec.Code, rec.Body)
		}
		return decode[entranceSheet](t, rec)
	}

	// before any result: five registered candidates, all pending; the withdrawn one is not listed
	if p := list(registrar, ""); p.Page.Total != 5 || byName(p)["Asha"].Outcome != "pending" || byName(p)["Farah"].Outcome != "" {
		t.Fatalf("pending list = %+v", p)
	}
	if sh := sheet(registrar, exam); sh.Candidates != 5 || sh.Pending != 5 || sh.Published || sh.MaxMarks != 50 || sh.PassingMarks != 20 {
		t.Errorf("sheet = %+v", sh)
	}

	// marks, equal marks sharing a rank, half marks, an absent candidate; the Registrar enters results
	if code, body := save(registrar, exam, entry("Asha", "45")+","+entry("Bina", "30")+","+entry("Chetan", "30")+","+entry("Dev", "19.5")); code != http.StatusOK {
		t.Fatalf("save = %d %s", code, body)
	}
	got := byName(list(registrar, ""))
	rank := func(n string) int {
		if got[n].Rank == nil {
			return 0
		}
		return *got[n].Rank
	}
	if rank("Asha") != 1 || rank("Bina") != 2 || rank("Chetan") != 2 || rank("Dev") != 4 {
		t.Errorf("ranks = %d %d %d %d, want 1 2 2 4", rank("Asha"), rank("Bina"), rank("Chetan"), rank("Dev"))
	}
	if !got["Asha"].Qualified || !got["Chetan"].Qualified || got["Dev"].Qualified || got["Dev"].Outcome != "not_qualified" || got["Esha"].Outcome != "pending" {
		t.Errorf("outcomes = %+v", got)
	}
	// marks equal to the passing marks qualify
	if code, _ := save(registrar, exam, entry("Dev", "20")+","+entry("Esha", "")); code != http.StatusOK {
		t.Fatalf("second save = %d", code)
	}
	got = byName(list(registrar, ""))
	if got["Dev"].Outcome != "qualified" || rank("Dev") != 4 || got["Esha"].Outcome != "absent" || got["Esha"].Rank != nil || got["Esha"].Marks != nil || got["Esha"].Absent == nil || !*got["Esha"].Absent {
		t.Errorf("after second save = %+v", got)
	}
	// a re-save changes ranks of the others too
	if code, _ := save(registrar, exam, entry("Bina", "48")); code != http.StatusOK {
		t.Fatal("re-save failed")
	}
	if got = byName(list(registrar, "")); rank("Bina") != 1 || rank("Asha") != 2 || rank("Chetan") != 3 || rank("Dev") != 4 {
		t.Errorf("ranks after re-save = %d %d %d %d", rank("Bina"), rank("Asha"), rank("Chetan"), rank("Dev"))
	}
	if sh := sheet(registrar, exam); sh.Qualified != 4 || sh.NotQualified != 0 || sh.Absent != 1 || sh.Candidates != 5 || sh.Pending != 0 {
		t.Errorf("sheet counts = %+v", sh)
	}
	// before publishing, withdrawing the top scorer moves everyone up at once; registering again puts the rank back
	if r := s.call("POST", "/entrance-exam-registrations/"+reg["Bina"]+"/withdraw", boss, ""); r.Code != http.StatusOK {
		t.Fatal("withdraw the top scorer")
	}
	if got = byName(list(registrar, "")); got["Bina"].RollNumber != 0 || rank("Asha") != 1 || rank("Chetan") != 2 || rank("Dev") != 3 {
		t.Errorf("ranks after the top scorer withdrew = %d %d %d (Bina listed: %v), want 1 2 3", rank("Asha"), rank("Chetan"), rank("Dev"), got["Bina"].RollNumber != 0)
	}
	if r := s.call("POST", "/entrance-exam-registrations", boss, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":[%q]}`, exam, mustRegistrationApplicant(t, s, reg["Bina"]))); r.Code != http.StatusOK {
		t.Fatalf("register Bina again = %d %s", r.Code, r.Body)
	}
	if got = byName(list(registrar, "")); rank("Bina") != 1 || rank("Asha") != 2 || rank("Chetan") != 3 || rank("Dev") != 4 {
		t.Errorf("ranks after Bina came back = %d %d %d %d, want 1 2 3 4", rank("Bina"), rank("Asha"), rank("Chetan"), rank("Dev"))
	}
	// who entered the marks and when is kept on the result row (never in the audit trail)
	var by *string
	if err := s.adm.QueryRow(bg, `SELECT updated_by::text FROM entrance_exam_results WHERE registration_id = $1::uuid`, reg["Bina"]).Scan(&by); err != nil || by == nil {
		t.Errorf("updated_by of a saved result = %v (%v)", by, err)
	}

	// filters, sort and search
	if n := list(registrar, "&outcome=absent").Page.Total; n != 1 {
		t.Errorf("absent filter = %d, want 1", n)
	}
	if p := list(registrar, "&sort=rank"); p.Items[0].RollNumber != byName(p)["Bina"].RollNumber {
		t.Errorf("rank sort = %+v", p)
	}
	if p := list(registrar, "&sort=rank"); p.Items[len(p.Items)-1].Outcome != "absent" {
		t.Errorf("unranked candidates should come last: %+v", p.Items)
	}
	if n := list(registrar, "&q=chetan").Page.Total; n != 1 {
		t.Errorf("search = %d, want 1", n)
	}
	if r := s.call("GET", "/entrance-exam-results", registrar, ""); r.Code != http.StatusBadRequest {
		t.Errorf("list without an exam = %d, want 400", r.Code)
	}
	if r := s.call("GET", "/entrance-exam-results?entranceExamId="+exam+"&outcome=great", registrar, ""); r.Code != http.StatusBadRequest {
		t.Errorf("unknown outcome = %d, want 400", r.Code)
	}

	// validation: nothing is saved when one entry is refused
	for name, c := range map[string]struct{ items, code string }{
		"above the maximum": {entry("Asha", "51"), "out_of_range"},
		"negative":          {entry("Asha", "-1"), "out_of_range"},
		"three decimals":    {entry("Asha", "10.125"), "too_precise"},
		"absent with marks": {fmt.Sprintf(`{"registrationId":%q,"absent":true,"marks":3}`, reg["Asha"]), "marks_with_absent"},
		"no marks":          {fmt.Sprintf(`{"registrationId":%q,"absent":false}`, reg["Asha"]), `"required"`},
		"withdrawn":         {entry("Farah", "10"), "not_a_candidate"},
		"other exam's":      {entry("Gita", "10"), "not_a_candidate"},
		"duplicate":         {entry("Asha", "10") + "," + entry("Asha", "11"), "duplicate"},
		"all or none":       {entry("Asha", "10") + "," + entry("Bina", "99"), "items[1].marks"},
	} {
		if code, body := save(registrar, exam, c.items); code != http.StatusBadRequest || !strings.Contains(body, c.code) {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if code, _ := save(registrar, "00000000-0000-0000-0000-000000000008", entry("Asha", "10")); code != http.StatusNotFound {
		t.Errorf("unknown exam = %d, want 404", code)
	}
	if a := byName(list(registrar, ""))["Asha"]; a.Marks == nil || *a.Marks != 45 {
		t.Errorf("a refused batch changed Asha: %+v", a)
	}

	// publishing: only edit holders; every candidate needs a result
	if r := s.call("POST", "/entrance-exam-result-sheets/"+exam+"/publish", registrar, ""); r.Code != http.StatusForbidden {
		t.Errorf("registrar publish = %d, want 403", r.Code)
	}
	if r := s.call("POST", "/entrance-exam-result-sheets/"+other+"/publish", principal, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "results_incomplete") {
		t.Errorf("publish with a pending candidate = %d %s", r.Code, r.Body)
	}
	empty := mk("/entrance-exams", entranceExamBody(year, ""))
	if r := s.call("POST", "/entrance-exam-result-sheets/"+empty+"/publish", principal, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "no_candidates") {
		t.Errorf("publish with no candidates = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/entrance-exam-result-sheets/"+exam+"/publish", principal, ""); r.Code != http.StatusOK || !decode[entranceSheet](t, r).Published {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/entrance-exam-result-sheets/"+exam+"/publish", principal, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already_published") {
		t.Errorf("publish twice = %d %s", r.Code, r.Body)
	}

	// after publishing the results are read-only
	if code, body := save(boss, exam, entry("Asha", "10")); code != http.StatusConflict || !strings.Contains(body, `"published"`) {
		t.Errorf("save after publishing = %d %s", code, body)
	}
	// the database refuses it for the runtime role (the one the API connects as): update, delete, trigger changes, truncate
	const check_violation, insufficient_privilege = "23514", "42501"
	for sql, want := range map[string]string{
		`UPDATE entrance_exam_results SET marks = 1 WHERE registration_id = '` + reg["Asha"] + `'`: check_violation,
		`DELETE FROM entrance_exam_results WHERE registration_id = '` + reg["Asha"] + `'`:          check_violation,
		`UPDATE entrance_exam_result_publications SET passing_marks = 1`:                           check_violation,
		`DELETE FROM entrance_exam_result_publications`:                                            check_violation,
		`ALTER TABLE entrance_exam_results DISABLE TRIGGER entrance_exam_results_frozen`:           insufficient_privilege,
		`ALTER TABLE entrance_exam_result_publications DISABLE TRIGGER USER`:                       insufficient_privilege,
		`ALTER TABLE entrance_exam_result_corrections DISABLE TRIGGER USER`:                        insufficient_privilege,
		`TRUNCATE entrance_exam_results CASCADE`:                                                   insufficient_privilege,
		`TRUNCATE entrance_exam_result_publications CASCADE`:                                       insufficient_privilege,
		`TRUNCATE entrance_exam_result_corrections`:                                                insufficient_privilege,
	} {
		if got := s.appExec(t, sql); got != want {
			t.Errorf("as the app role, %s -> SQLSTATE %q, want %q", sql, got, want)
		}
	}
	// the passing marks stay as they were when published, whatever the exam says later
	if _, err := s.adm.Exec(bg, `UPDATE entrance_exams SET passing_marks = 40 WHERE id = $1::uuid`, exam); err != nil {
		t.Fatal(err)
	}
	got = byName(list(registrar, ""))
	if got["Chetan"].Outcome != "qualified" || sheet(registrar, exam).PassingMarks != 20 {
		t.Errorf("passing marks moved after publishing: %+v %+v", got["Chetan"], sheet(registrar, exam))
	}
	// a withdrawal after publishing does not change the published ranks
	if r := s.call("POST", "/entrance-exam-registrations/"+reg["Bina"]+"/withdraw", boss, ""); r.Code != http.StatusOK {
		t.Fatal("withdraw Bina")
	}
	if p := list(registrar, ""); p.Page.Total != 4 || rank2(byName(p)["Asha"]) != 2 {
		t.Errorf("after a withdrawal = %+v", p)
	}
	if r := s.call("POST", "/entrance-exam-registrations", boss, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":[%q]}`, exam, mustRegistrationApplicant(t, s, reg["Bina"]))); r.Code != http.StatusOK {
		t.Fatalf("register Bina again = %d %s", r.Code, r.Body)
	}

	// corrections: edit holders only, a reason, a real change, within the frozen maximum
	correct := func(tok, n, body string) (int, string) {
		rec := s.call("POST", "/entrance-exam-results/"+reg[n]+"/correct", tok, body)
		return rec.Code, rec.Body.String()
	}
	const reason = "Marks re-added from the answer sheet"
	good := fmt.Sprintf(`{"absent":false,"marks":49,"reason":%q}`, reason)
	if code, _ := correct(registrar, "Asha", good); code != http.StatusForbidden {
		t.Errorf("registrar correct = %d, want 403", code)
	}
	for name, c := range map[string]struct{ body, code string }{
		"no reason":     {`{"absent":false,"marks":49,"reason":"  "}`, "reason"},
		"short reason":  {`{"absent":false,"marks":49,"reason":"typo"}`, "reason"},
		"above max":     {fmt.Sprintf(`{"absent":false,"marks":51,"reason":%q}`, reason), "out_of_range"},
		"unchanged":     {fmt.Sprintf(`{"absent":false,"marks":45,"reason":%q}`, reason), "unchanged"},
		"marks, absent": {fmt.Sprintf(`{"absent":true,"marks":4,"reason":%q}`, reason), "marks_with_absent"},
	} {
		if code, body := correct(principal, "Asha", c.body); code != http.StatusBadRequest || !strings.Contains(body, c.code) {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if code, body := correct(principal, "Asha", good); code != http.StatusOK || !strings.Contains(body, `"correctionCount":1`) || !strings.Contains(body, `"marks":49`) {
		t.Fatalf("correct = %d %s", code, body)
	}
	got = byName(list(registrar, ""))
	if rank("Asha") != 1 || rank("Bina") != 2 || rank("Chetan") != 3 || rank("Dev") != 4 {
		t.Errorf("ranks after correction = %d %d %d %d, want 1 2 3 4", rank("Asha"), rank("Bina"), rank("Chetan"), rank("Dev"))
	}
	var before, after float64
	var why string
	if err := s.adm.QueryRow(bg, `SELECT before_marks, after_marks, reason FROM entrance_exam_result_corrections WHERE result_id = (SELECT id FROM entrance_exam_results WHERE registration_id = $1::uuid)`, reg["Asha"]).Scan(&before, &after, &why); err != nil || before != 45 || after != 49 || why != reason {
		t.Errorf("correction row = %v %v %q (%v)", before, after, why, err)
	}
	for _, sql := range []string{`DELETE FROM entrance_exam_result_corrections`, `UPDATE entrance_exam_result_corrections SET reason = 'edited reason'`} {
		if got := s.appExec(t, sql); got != "23514" {
			t.Errorf("as the app role, %s -> SQLSTATE %q, want 23514", sql, got)
		}
	}
	var by2 *string
	if err := s.adm.QueryRow(bg, `SELECT corrected_by::text FROM entrance_exam_result_corrections LIMIT 1`).Scan(&by2); err != nil || by2 == nil {
		t.Errorf("corrected_by = %v (%v)", by2, err)
	}
	// a correction on an exam that is not published is refused: use the save
	if code, body := correct(principal, "Gita", good); code != http.StatusConflict || !strings.Contains(body, "not_published") {
		t.Errorf("correct before publishing = %d %s", code, body)
	}

	// a tenant purge may remove the results and their history, but only when it declares itself (shikshit.tenant_purge);
	// the deletes are rolled back here so the rest of the test goes on. (Deleting the whole tenant row is stopped earlier
	// by the system-role guard, which is outside this item.)
	purge := func(flag string) error {
		tx, err := s.adm.Begin(bg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(bg) }()
		if flag != "" {
			if _, err := tx.Exec(bg, `SELECT set_config('shikshit.tenant_purge', $1, true)`, flag); err != nil {
				t.Fatal(err)
			}
		}
		for _, table := range []string{"entrance_exam_result_corrections", "entrance_exam_results", "entrance_exam_result_publications"} {
			if _, err := tx.Exec(bg, `DELETE FROM `+table+` WHERE tenant_id = $1`, s.tenantID); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		return nil
	}
	if err := purge(""); err == nil {
		t.Errorf("the history was deletable without the purge flag")
	}
	if err := purge("off"); err == nil {
		t.Errorf("purge flag 'off' let the history be deleted")
	}
	if err := purge("on"); err != nil {
		t.Errorf("a purge could not delete the history: %v", err)
	}

	// who may use it
	tina := s.signIn(t, "tina").AccessToken
	refused := map[string]string{"teacher": tina, "accountant": s.signIn(t, "acct").AccessToken,
		"parent": s.addRoleUser(t, "papa", "parent"), "student": s.addRoleUser(t, "kid", "student")}
	for who, tok := range refused {
		for _, path := range []string{"/entrance-exam-results?entranceExamId=" + exam, "/entrance-exam-results/" + reg["Asha"], "/entrance-exam-result-sheets/" + exam} {
			if r := s.call("GET", path, tok, ""); r.Code != http.StatusForbidden {
				t.Errorf("%s GET %s = %d, want 403", who, path, r.Code)
			}
		}
		if code, _ := save(tok, exam, entry("Asha", "1")); code != http.StatusForbidden {
			t.Errorf("%s save = %d, want 403", who, code)
		}
	}
	tAccess, _ := s.access(t, "tina")
	if contains(tAccess.Scopes["exm.entrance_exam_results"], "tenant") || len(tAccess.Scopes["exm.entrance_exam_results"]) > 0 {
		t.Errorf("teacher scopes for results = %v, want none", tAccess.Scopes["exm.entrance_exam_results"])
	}
	nav, _ := s.access(t, "clerk")
	offered := false
	for _, n := range nav.Workspace.Navigation {
		offered = offered || n.ScreenID == "entrance_exam_results"
	}
	if !offered {
		t.Errorf("registrar is not offered the entrance exam results screen")
	}

	// another institute's candidates are out of reach
	var otherExam, otherReg string
	if err := s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2027-04-01', '2028-03-31' FROM t RETURNING tenant_id, id),
		c AS (INSERT INTO classes (tenant_id, code, name) SELECT id, 'C', 'C' FROM t RETURNING id),
		e AS (INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
			SELECT tenant_id, id, 'Rival test', '2027-01-10', '10:00', '11:00', 40, 10 FROM y RETURNING tenant_id, id),
		g AS (INSERT INTO student_registrations (tenant_id, applied_on, first_name, date_of_birth, guardian_phone, class_id, year_id)
			SELECT y.tenant_id, '2026-05-01', 'Rival', '2021-01-01', '9876543210', c.id, y.id FROM y, c RETURNING tenant_id, id),
		x AS (INSERT INTO entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id) SELECT e.tenant_id, e.id, g.id FROM e, g RETURNING id)
		SELECT e.id::text, x.id::text FROM e, x`).Scan(&otherExam, &otherReg); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][2]string{{"GET", "/entrance-exam-results/" + otherReg}, {"GET", "/entrance-exam-result-sheets/" + otherExam},
		{"POST", "/entrance-exam-result-sheets/" + otherExam + "/publish"}} {
		if r := s.call(o[0], o[1], boss, ""); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s %s = %d, want 404", o[0], o[1], r.Code)
		}
	}
	if r := s.call("POST", "/entrance-exam-results/"+otherReg+"/correct", boss, good); r.Code != http.StatusNotFound {
		t.Errorf("correct another institute's candidate = %d, want 404", r.Code)
	}
	if code, _ := save(boss, otherExam, fmt.Sprintf(`{"registrationId":%q,"absent":true}`, otherReg)); code != http.StatusNotFound {
		t.Errorf("save for another institute's exam = %d, want 404", code)
	}
	if r := s.call("GET", "/entrance-exam-results?entranceExamId="+otherExam, boss, ""); strings.Contains(r.Body.String(), "Rival") {
		t.Errorf("list shows another institute: %s", r.Body)
	}

	// reads are audited; no audit row holds a name, marks or the reason
	var reads, writes, leaks int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action IN ('entrance_exam_results.list', 'entrance_exam_results.view')),
		count(*) FILTER (WHERE action IN ('entrance_exam_results.save', 'entrance_exam_results.publish', 'entrance_exam_results.correct')),
		count(*) FILTER (WHERE coalesce(after::text, '') || coalesce(before::text, '') ~* 'asha|chetan|rao|answer sheet|"marks"')
		FROM audit_log WHERE action LIKE 'entrance_exam_results.%'`).Scan(&reads, &writes, &leaks); err != nil {
		t.Fatal(err)
	}
	if reads == 0 || writes != 5 || leaks != 0 {
		t.Errorf("audit: %d reads, %d writes, %d leaking rows", reads, writes, leaks)
	}
}

func rank2(r entranceResult) int {
	if r.Rank == nil {
		return 0
	}
	return *r.Rank
}

// mustRegistrationApplicant returns the admission registration (applicant) id behind an entrance exam registration.
func mustRegistrationApplicant(t *testing.T, s accessStack, regID string) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `SELECT student_registration_id::text FROM entrance_exam_registrations WHERE id = $1::uuid`, regID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
