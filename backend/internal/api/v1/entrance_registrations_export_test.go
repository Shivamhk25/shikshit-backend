package apiv1_test

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type entranceRegRow struct {
	ID, EntranceExamCode, EntranceExamTitle, ExamDate, ApplicationNumber, ApplicantName, ClassName, Status string
	RollNumber                                                                                             int
}

// neutralised is what the export must write for a cell a spreadsheet would run as a formula.
func neutralised(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// TestEntranceExamCandidatesExport: the CSV export (A-35 d) holds the rows the list shows for the same filters, search
// and sort, in the same order; formula cells are neutralised and commas and quotes quoted; more than 5000 rows answer
// 422 rather than a cut file; the Registrar and the Teacher export, the Accountant, Parent and Student are refused;
// another institute's rows never appear; each export writes one audit row with the filters and the row count, never
// the search text or a name.
func TestEntranceExamCandidatesExport(t *testing.T) {
	s := newAccessStack(t)
	boss, principal, registrar, teacher := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"2027","name":"2027-28","startDate":"2027-04-01","endDate":"2028-03-31"}`)
	one, two := mk("/classes", `{"code":"I","name":"Class 1","displayOrder":1}`), mk("/classes", `{"code":"II","name":"@Class 2","displayOrder":2}`)
	applicant := func(first, class string) string {
		return mk("/student-registrations", fmt.Sprintf(`{"appliedOn":"2026-05-01","firstName":%q,"lastName":"Rao","dateOfBirth":"2021-06-01","guardianName":"Meera Rao","guardianPhone":"9876543210","classId":%q,"yearId":%q}`, first, class, year))
	}
	asha, ravi, eq, plus, minus := applicant("Asha", one), applicant(`Ravi, "RK"`, one), applicant(`=HYPERLINK("http://x")`, two), applicant("+91", one), applicant("-Minus", two)
	examA := mk("/entrance-exams", entranceExamBody(year, ""))
	examB := mk("/entrance-exams", strings.Replace(entranceExamBody(year, ""), "Class 1 admission test", "=Formula test", 1))
	register := func(exam string, ids ...string) {
		t.Helper()
		if rec := s.call("POST", "/entrance-exam-registrations", principal, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":["%s"]}`, exam, strings.Join(ids, `","`))); rec.Code != http.StatusOK {
			t.Fatalf("register = %d %s", rec.Code, rec.Body)
		}
	}
	register(examA, asha, ravi, eq, plus)
	register(examB, minus, asha, ravi)
	list := func(query string) []entranceRegRow {
		t.Helper()
		rec := s.call("GET", "/entrance-exam-registrations?pageSize=100&"+query, registrar, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, rec.Code, rec.Body)
		}
		return decode[struct{ Items []entranceRegRow }](t, rec).Items
	}
	// one withdrawn candidate, so the status filter has something to tell apart
	if r := list("q=" + url.QueryEscape("+91")); len(r) != 1 {
		t.Fatalf("find +91 = %+v", r)
	} else if rec := s.call("POST", "/entrance-exam-registrations/"+r[0].ID+"/withdraw", principal, ""); rec.Code != http.StatusOK {
		t.Fatalf("withdraw = %d %s", rec.Code, rec.Body)
	}

	exports := 0
	export := func(tok, query string) *httptest.ResponseRecorder {
		t.Helper()
		rec := s.call("GET", "/entrance-exam-registrations/export.csv?"+query, tok, "")
		if rec.Code == http.StatusOK {
			exports++
		}
		return rec
	}
	rows := func(rec *httptest.ResponseRecorder) [][]string {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("export = %d %s", rec.Code, rec.Body)
		}
		all, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
		if err != nil {
			t.Fatalf("export is not CSV: %v\n%s", err, rec.Body)
		}
		if strings.Join(all[0], "|") != "Exam code|Exam title|Exam date|Roll number|Application number|Applicant name|Class|Status" {
			t.Fatalf("header = %v", all[0])
		}
		return all[1:]
	}

	// the same filters, search and sort give the list's rows in the list's order
	for _, q := range []string{"", "entranceExamId=" + examA, "status=withdrawn", "status=registered&entranceExamId=" + examB, "q=asha",
		"q=" + url.QueryEscape(`"RK"`) + "&sort=-entranceExamCode", "sort=-rollNumber,applicant", "sort=applicant&entranceExamId=" + examA} {
		want, got := list(q), rows(export(registrar, q))
		if len(want) == 0 || len(got) != len(want) {
			t.Errorf("export %q: %d rows, list %d", q, len(got), len(want))
			continue
		}
		for i, w := range want {
			row := []string{w.EntranceExamCode, w.EntranceExamTitle, w.ExamDate, strconv.Itoa(w.RollNumber), w.ApplicationNumber, w.ApplicantName, w.ClassName, w.Status}
			for j := range row {
				row[j] = neutralised(row[j])
			}
			if strings.Join(got[i], "|") != strings.Join(row, "|") {
				t.Errorf("export %q row %d = %v, want %v", q, i, got[i], row)
			}
		}
	}

	// headers, formula cells and quoting
	rec := export(teacher, "")
	if ct, cd, cc := rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"), rec.Header().Get("Cache-Control"); !strings.HasPrefix(ct, "text/csv") ||
		!regexp.MustCompile(`^attachment; filename="entrance-exam-candidates-\d{4}-\d{2}-\d{2}\.csv"$`).MatchString(cd) || cc != "no-store" {
		t.Errorf("headers: type %q, disposition %q, cache %q", ct, cd, cc)
	}
	body := rec.Body.String()
	for _, want := range []string{`"'=HYPERLINK(""http://x"") Rao"`, "'+91 Rao", "'-Minus Rao", "'@Class 2", "'=Formula test", `"Ravi, ""RK"" Rao"`} {
		if !strings.Contains(body, want) {
			t.Errorf("export lacks %s:\n%s", want, body)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		for _, cell := range strings.Split(line, ",") {
			if c := strings.TrimPrefix(cell, `"`); c != "" && strings.ContainsRune("=+-@", rune(c[0])) {
				t.Errorf("unsafe cell %q in line %q", cell, line)
			}
		}
	}
	if r := export(registrar, "sort=secret"); r.Code != http.StatusBadRequest {
		t.Errorf("unknown sort = %d, want 400", r.Code)
	}

	// the Registrar and the Teacher export (above); others are refused
	for who, tok := range map[string]string{"accountant": s.signIn(t, "acct").AccessToken, "parent": s.addRoleUser(t, "papa", "parent"), "student": s.addRoleUser(t, "kid", "student")} {
		if r := export(tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s export = %d, want 403", who, r.Code)
		}
	}

	// another institute's candidates never appear
	if _, err := s.adm.Exec(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2027-04-01', '2028-03-31' FROM t RETURNING tenant_id, id),
		c AS (INSERT INTO classes (tenant_id, code, name) SELECT id, 'C', 'C' FROM t RETURNING id),
		e AS (INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
			SELECT tenant_id, id, 'Rival test', '2027-01-10', '10:00', '11:00', 40, 10 FROM y RETURNING tenant_id, id),
		g AS (INSERT INTO student_registrations (tenant_id, applied_on, first_name, date_of_birth, guardian_phone, class_id, year_id)
			SELECT y.tenant_id, '2026-05-01', 'Rival', '2021-01-01', '9876543210', c.id, y.id FROM y, c RETURNING tenant_id, id)
		INSERT INTO entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id) SELECT e.tenant_id, e.id, g.id FROM e, g`); err != nil {
		t.Fatal(err)
	}
	if got := rows(export(boss, "")); len(got) != 7 || strings.Contains(fmt.Sprint(got), "Rival") {
		t.Errorf("export shows another institute or misses rows: %v", got)
	}

	// one audit row per export, with the filters and the row count, never the search text or a name
	var audited, withRows, leaks int
	if err := s.adm.QueryRow(bg, `SELECT count(*), count(*) FILTER (WHERE after ? 'rows' AND after ? 'entranceExamId' AND after ? 'status'),
		count(*) FILTER (WHERE after::text ~* 'asha|rao|ravi|rk|hyperlink')
		FROM audit_log WHERE tenant_id = $1 AND action = 'entrance_exam_registrations.export'`, s.tenantID).Scan(&audited, &withRows, &leaks); err != nil {
		t.Fatal(err)
	}
	if audited != exports || withRows != exports || leaks != 0 {
		t.Errorf("export audit: %d rows (%d with filters and count) for %d exports, %d with a name or search text", audited, withRows, exports, leaks)
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT (after->>'rows')::int FROM audit_log WHERE tenant_id = $1 AND action = 'entrance_exam_registrations.export'
		AND after->>'entranceExamId' = $2 AND after->>'status' = 'registered'`, s.tenantID, examB).Scan(&n); err != nil || n != 3 {
		t.Errorf("audited row count for exam B registered = %d (%v), want 3", n, err)
	}

	// more than 5000 rows answer 422 rather than a cut file, and nothing is audited; narrower filters still export
	if _, err := s.adm.Exec(bg, `WITH e AS (INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
			VALUES ($1, $2::uuid, 'Big test', '2027-01-20', '10:00', '11:00', 40, 10) RETURNING id),
		g AS (INSERT INTO student_registrations (tenant_id, applied_on, first_name, date_of_birth, guardian_phone, class_id, year_id)
			SELECT $1, '2026-05-01', 'Bulk', '2021-01-01', '9876543210', $3::uuid, $2::uuid FROM generate_series(1, 5001) RETURNING id)
		INSERT INTO entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id) SELECT $1, e.id, g.id FROM e, g`, s.tenantID, year, one); err != nil {
		t.Fatal(err)
	}
	before := exports
	if r := export(registrar, "status=registered"); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), `"code":"export_too_large"`) {
		t.Errorf("export above the cap = %d %s, want 422 export_too_large", r.Code, r.Body)
	}
	if got := rows(export(registrar, "entranceExamId="+examA)); len(got) != 4 {
		t.Errorf("narrowed export = %d rows, want 4", len(got))
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND action = 'entrance_exam_registrations.export'`, s.tenantID).Scan(&audited); err != nil || audited != before+1 {
		t.Errorf("audit rows after a refused and a narrowed export = %d, want %d", audited, before+1)
	}
}
