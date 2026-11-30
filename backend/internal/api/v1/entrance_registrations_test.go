package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type entranceReg struct {
	ID, EntranceExamCode, ApplicationNumber, ApplicantName, ClassName, Status, StudentRegistrationID string
	RollNumber                                                                                       int
}

type entranceRegBatch struct {
	Items                      []entranceReg
	Created, AlreadyRegistered int
}

// addRoleUser signs up a user holding one of the default roles (parent, student, ...).
func (s accessStack) addRoleUser(t *testing.T, name, role string) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	if _, err := s.adm.Exec(bg, `WITH u AS (INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id)
		INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, u.id, r.id FROM u, roles r WHERE r.tenant_id = $1 AND r.code = $4`, s.tenantID, name, hash, role); err != nil {
		t.Fatal(err)
	}
	return s.signIn(t, name).AccessToken
}

// TestEntranceExamRegistrationsFollowPermissionsAndRules: applicants of the exam's year and of a class it is mapped to
// are registered in one all-or-none batch, each with the exam's next roll number; repeating a call changes nothing; a
// withdrawn candidate keeps the number, cannot be withdrawn or registered again, and the number is not reused. The
// Principal manages, the Registrar only reads, the Teacher (class-section grant), Accountant, Parent and Student are
// refused; another institute's rows are out of reach; reads are audited without the search text or the name.
func TestEntranceExamRegistrationsFollowPermissionsAndRules(t *testing.T) {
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
	other := mk("/academic-years", `{"code":"2028","name":"2028-29","startDate":"2028-04-01","endDate":"2029-03-31"}`)
	one, two := mk("/classes", `{"code":"I","name":"Class 1","displayOrder":1}`), mk("/classes", `{"code":"II","name":"Class 2","displayOrder":2}`)
	applicant := func(first, class, yr string) string {
		return mk("/student-registrations", fmt.Sprintf(`{"appliedOn":"2026-05-01","firstName":%q,"lastName":"Rao","dateOfBirth":"2021-06-01","guardianName":"Meera Rao","guardianPhone":"9876543210","classId":%q,"yearId":%q}`, first, class, yr))
	}
	asha, bina, chetan, dev, esha := applicant("Asha", one, year), applicant("Bina", one, year), applicant("Chetan", two, year), applicant("Dev", one, other), applicant("Esha", one, year)
	mapped, open := mk("/entrance-exams", entranceExamBody(year, "")), mk("/entrance-exams", entranceExamBody(year, ""))
	mk("/entrance-exam-mappings", fmt.Sprintf(`{"entranceExamId":%q,"classId":%q}`, mapped, one))
	register := func(tok, exam string, ids ...string) (int, string) {
		t.Helper()
		rec := s.call("POST", "/entrance-exam-registrations", tok, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":["%s"]}`, exam, strings.Join(ids, `","`)))
		return rec.Code, rec.Body.String()
	}
	batch := func(exam string, ids ...string) entranceRegBatch {
		t.Helper()
		rec := s.call("POST", "/entrance-exam-registrations", principal, fmt.Sprintf(`{"entranceExamId":%q,"studentRegistrationIds":["%s"]}`, exam, strings.Join(ids, `","`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("register = %d %s", rec.Code, rec.Body)
		}
		return decode[entranceRegBatch](t, rec)
	}
	list := func(tok, query string) entranceRegPage {
		t.Helper()
		rec := s.call("GET", "/entrance-exam-registrations"+query, tok, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, rec.Code, rec.Body)
		}
		return decode[entranceRegPage](t, rec)
	}

	// a repeated id counts once; roll numbers follow the request order
	b := batch(mapped, asha, bina, asha)
	if b.Created != 2 || b.AlreadyRegistered != 0 || len(b.Items) != 2 || b.Items[0].RollNumber != 1 || b.Items[1].RollNumber != 2 ||
		b.Items[0].ApplicantName != "Asha Rao" || b.Items[0].ClassName != "Class 1" || !strings.HasPrefix(b.Items[0].ApplicationNumber, "REG-") || !strings.HasPrefix(b.Items[0].EntranceExamCode, "EEX-") {
		t.Fatalf("first batch = %+v", b)
	}
	ashaReg, binaReg := b.Items[0], b.Items[1]
	if again := batch(mapped, bina); again.Created != 0 || again.AlreadyRegistered != 1 || again.Items[0].ID != binaReg.ID || again.Items[0].RollNumber != 2 {
		t.Errorf("repeat = %+v", again)
	}
	// each exam numbers its own candidates; an exam with no mapped class takes any class of its year
	if o := batch(open, chetan); o.Items[0].RollNumber != 1 {
		t.Errorf("other exam roll = %d, want 1", o.Items[0].RollNumber)
	}
	for name, c := range map[string]struct {
		ids  []string
		code string
	}{
		"class not mapped":  {[]string{chetan}, "class_not_mapped"},
		"another year":      {[]string{dev}, "other_year"},
		"unknown applicant": {[]string{"00000000-0000-0000-0000-000000000009"}, "not_found"},
		"all or none":       {[]string{esha, dev}, "studentRegistrationIds[1]"},
	} {
		if code, body := register(principal, mapped, c.ids...); code != http.StatusBadRequest || !strings.Contains(body, c.code) {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if code, body := register(principal, "00000000-0000-0000-0000-000000000008", esha); code != http.StatusBadRequest || !strings.Contains(body, "not_found") {
		t.Errorf("unknown exam = %d %s", code, body)
	}
	if code, _ := register(principal, mapped); code != http.StatusBadRequest {
		t.Errorf("no applicants = %d, want 400", code)
	}
	if n := list(registrar, "?entranceExamId="+mapped).Page.Total; n != 2 {
		t.Errorf("candidates after refused batches = %d, want 2", n)
	}

	// withdrawing keeps the roll number; a withdrawn row is final and its number is not given again
	wd := s.call("POST", "/entrance-exam-registrations/"+binaReg.ID+"/withdraw", principal, "")
	if w := decode[entranceReg](t, wd); wd.Code != http.StatusOK || w.Status != "withdrawn" || w.RollNumber != 2 {
		t.Errorf("withdraw = %d %s", wd.Code, wd.Body)
	}
	if r := s.call("POST", "/entrance-exam-registrations/"+binaReg.ID+"/withdraw", principal, ""); r.Code != http.StatusConflict {
		t.Errorf("withdraw twice = %d, want 409", r.Code)
	}
	if code, body := register(principal, mapped, bina); code != http.StatusBadRequest || !strings.Contains(body, "withdrawn") {
		t.Errorf("register withdrawn = %d %s", code, body)
	}
	if e := batch(mapped, esha); e.Items[0].RollNumber != 3 {
		t.Errorf("roll after a withdrawal = %d, want 3", e.Items[0].RollNumber)
	}

	// filters, search, sort and paging
	for q, want := range map[string]int{"?status=withdrawn": 1, "?status=registered&entranceExamId=" + mapped: 2, "?q=" + ashaReg.ApplicationNumber: 1, "?q=chetan": 1, "": 4} {
		if n := list(registrar, q).Page.Total; n != want {
			t.Errorf("list %q = %d, want %d", q, n, want)
		}
	}
	if p := list(registrar, "?entranceExamId="+mapped+"&sort=-rollNumber&pageSize=1&page=2"); len(p.Items) != 1 || p.Items[0].RollNumber != 2 || p.Page.Total != 3 {
		t.Errorf("sorted page = %+v", p)
	}
	if r := s.call("GET", "/entrance-exam-registrations?sort=secret", registrar, ""); r.Code != http.StatusBadRequest {
		t.Errorf("unknown sort = %d, want 400", r.Code)
	}
	if r := s.call("GET", "/entrance-exam-registrations/"+ashaReg.ID, registrar, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"applicantName":"Asha Rao"`) {
		t.Errorf("registrar get = %d %s", r.Code, r.Body)
	}

	// an exam or an application with a registered candidate cannot be deleted
	for _, path := range []string{"/entrance-exams/" + open, "/student-registrations/" + asha} {
		if r := s.call("DELETE", path, boss, ""); r.Code != http.StatusConflict {
			t.Errorf("delete %s = %d, want 409 %s", path, r.Code, r.Body)
		}
	}

	// the Registrar reads only; the Teacher's class-section grant does not reach applicants; others have no access
	if code, _ := register(registrar, mapped, esha); code != http.StatusForbidden {
		t.Errorf("registrar register = %d, want 403", code)
	}
	if r := s.call("POST", "/entrance-exam-registrations/"+ashaReg.ID+"/withdraw", registrar, ""); r.Code != http.StatusForbidden {
		t.Errorf("registrar withdraw = %d, want 403", r.Code)
	}
	refused := map[string]string{"teacher": s.signIn(t, "tina").AccessToken, "accountant": s.signIn(t, "acct").AccessToken,
		"parent": s.addRoleUser(t, "papa", "parent"), "student": s.addRoleUser(t, "kid", "student")}
	for who, tok := range refused {
		for _, path := range []string{"/entrance-exam-registrations", "/entrance-exam-registrations/" + ashaReg.ID} {
			if r := s.call("GET", path, tok, ""); r.Code != http.StatusForbidden {
				t.Errorf("%s GET %s = %d, want 403", who, path, r.Code)
			}
		}
		if code, _ := register(tok, mapped, esha); code != http.StatusForbidden {
			t.Errorf("%s register = %d, want 403", who, code)
		}
	}
	nav, _ := s.access(t, "clerk")
	offered := false
	for _, n := range nav.Workspace.Navigation {
		offered = offered || n.ScreenID == "entrance_exam_registrations"
	}
	if !offered {
		t.Errorf("registrar is not offered the entrance exam registrations screen")
	}

	// another institute's candidates are invisible and its exam and applicants cannot be used
	var otherExam, otherApplicant, otherReg string
	if err := s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2027-04-01', '2028-03-31' FROM t RETURNING tenant_id, id),
		c AS (INSERT INTO classes (tenant_id, code, name) SELECT id, 'C', 'C' FROM t RETURNING id),
		e AS (INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
			SELECT tenant_id, id, 'Rival test', '2027-01-10', '10:00', '11:00', 40, 10 FROM y RETURNING tenant_id, id),
		g AS (INSERT INTO student_registrations (tenant_id, applied_on, first_name, date_of_birth, guardian_phone, class_id, year_id)
			SELECT y.tenant_id, '2026-05-01', 'Rival', '2021-01-01', '9876543210', c.id, y.id FROM y, c RETURNING tenant_id, id),
		x AS (INSERT INTO entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id) SELECT e.tenant_id, e.id, g.id FROM e, g RETURNING id)
		SELECT e.id::text, g.id::text, x.id::text FROM e, g, x`).Scan(&otherExam, &otherApplicant, &otherReg); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/entrance-exam-registrations", boss, ""); strings.Contains(r.Body.String(), otherReg) || strings.Contains(r.Body.String(), "Rival") {
		t.Errorf("list shows another institute: %s", r.Body)
	}
	for _, o := range [][2]string{{"GET", "/entrance-exam-registrations/" + otherReg}, {"POST", "/entrance-exam-registrations/" + otherReg + "/withdraw"}} {
		if r := s.call(o[0], o[1], boss, ""); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if code, _ := register(boss, otherExam, esha); code != http.StatusBadRequest {
		t.Errorf("register for another institute's exam = %d, want 400", code)
	}
	if code, _ := register(boss, open, otherApplicant); code != http.StatusBadRequest {
		t.Errorf("register another institute's applicant = %d, want 400", code)
	}

	// reads are audited; no audit row carries the search text or an applicant's name
	var reads, writes, leaks int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action IN ('entrance_exam_registrations.list', 'entrance_exam_registrations.view')),
		count(*) FILTER (WHERE action IN ('entrance_exam_registrations.create', 'entrance_exam_registrations.withdraw')),
		count(*) FILTER (WHERE coalesce(after::text, '') || coalesce(before::text, '') ~* 'chetan|asha|rao')
		FROM audit_log WHERE resource_type = 'entrance_exam_registration'`).Scan(&reads, &writes, &leaks); err != nil {
		t.Fatal(err)
	}
	if reads < 7 || writes != 5 || leaks != 0 {
		t.Errorf("audit: reads %d (want >= 7), writes %d (want 5), rows with personal data %d", reads, writes, leaks)
	}
}

type entranceRegPage struct {
	Items []entranceReg
	Page  struct{ Total int }
}
