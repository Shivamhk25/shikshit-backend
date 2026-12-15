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
	Items                                    []entranceReg
	Created, ReRegistered, AlreadyRegistered int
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
// are registered in one all-or-none batch, each with the exam's next roll number; repeating a call changes nothing;
// rejected and withdrawn applications are refused (A-35 b); a withdrawn candidate keeps the number, which is not reused,
// and registering them again brings back the same row with the same number (A-35 c). The Principal and the Teacher
// (school-wide, A-35 a) manage, the Registrar only reads, the Accountant, Parent and Student are refused; another
// institute's rows are out of reach; reads are audited without the search text or the name.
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
	closed := func(first, status string) string {
		return mk("/student-registrations", fmt.Sprintf(`{"appliedOn":"2026-05-01","firstName":%q,"lastName":"Rao","dateOfBirth":"2021-06-01","guardianName":"Meera Rao","guardianPhone":"9876543210","classId":%q,"yearId":%q,"status":%q}`, first, one, year, status))
	}
	farah, gita := closed("Farah", "rejected"), closed("Gita", "withdrawn")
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
		"rejected":          {[]string{farah}, "application_rejected"},
		"withdrawn":         {[]string{esha, gita}, `"code":"application_withdrawn","field":"studentRegistrationIds[1]"`},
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

	// withdrawing keeps the roll number, and the number is not given to anyone else
	withdraw := func(tok, id string) {
		t.Helper()
		wd := s.call("POST", "/entrance-exam-registrations/"+id+"/withdraw", tok, "")
		if w := decode[entranceReg](t, wd); wd.Code != http.StatusOK || w.Status != "withdrawn" {
			t.Fatalf("withdraw = %d %s", wd.Code, wd.Body)
		}
	}
	withdraw(principal, binaReg.ID)
	if r := s.call("POST", "/entrance-exam-registrations/"+binaReg.ID+"/withdraw", principal, ""); r.Code != http.StatusConflict {
		t.Errorf("withdraw twice = %d, want 409", r.Code)
	}
	if e := batch(mapped, esha); e.Items[0].RollNumber != 3 {
		t.Errorf("roll after a withdrawal = %d, want 3", e.Items[0].RollNumber)
	}
	// registering a withdrawn candidate again brings back the same row with the same roll number (A-35 c)
	if re := batch(mapped, bina, asha); re.Created != 0 || re.ReRegistered != 1 || re.AlreadyRegistered != 1 || len(re.Items) != 2 {
		t.Errorf("register again = %+v", re)
	} else if back := re.Items[1]; back.ID != binaReg.ID || back.RollNumber != 2 || back.Status != "registered" {
		t.Errorf("registered again = %+v, want row %s roll 2 registered", back, binaReg.ID)
	}
	if n := list(registrar, "?entranceExamId="+mapped).Page.Total; n != 3 {
		t.Errorf("candidates after registering again = %d, want 3 (one row per applicant)", n)
	}
	withdraw(principal, binaReg.ID)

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

	// the Teacher manages candidates for the whole school with no class section assigned (A-35 a)
	tina := s.signIn(t, "tina").AccessToken
	hari := applicant("Hari", two, year)
	if code, body := register(tina, open, hari); code != http.StatusOK || !strings.Contains(body, `"rollNumber":2`) {
		t.Errorf("teacher register = %d %s", code, body)
	}
	if p := list(tina, "?entranceExamId="+open+"&sort=rollNumber"); p.Page.Total != 2 || p.Items[1].ApplicantName != "Hari Rao" {
		t.Errorf("teacher list = %+v", p)
	}
	hariReg := list(tina, "?q=hari").Items[0].ID
	withdraw(tina, hariReg)
	if code, body := register(tina, open, hari); code != http.StatusOK || !strings.Contains(body, `"reRegistered":1`) || !strings.Contains(body, `"rollNumber":2`) {
		t.Errorf("teacher register again = %d %s", code, body)
	}
	// the grant widens no other exm resource: those stay limited to the teacher's class sections (the examinations
	// test checks a teacher cannot read another section's examination)
	tAccess, _ := s.access(t, "tina")
	for res, scopes := range tAccess.Scopes {
		if strings.HasPrefix(res, "exm.") && (res == "exm.entrance_exam_registrations") != contains(scopes, "tenant") {
			t.Errorf("teacher scopes for %s = %v", res, scopes)
		}
	}

	// the Registrar reads only; others have no access
	if code, _ := register(registrar, mapped, esha); code != http.StatusForbidden {
		t.Errorf("registrar register = %d, want 403", code)
	}
	if r := s.call("POST", "/entrance-exam-registrations/"+ashaReg.ID+"/withdraw", registrar, ""); r.Code != http.StatusForbidden {
		t.Errorf("registrar withdraw = %d, want 403", r.Code)
	}
	refused := map[string]string{"accountant": s.signIn(t, "acct").AccessToken,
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
		count(*) FILTER (WHERE action IN ('entrance_exam_registrations.create', 'entrance_exam_registrations.withdraw', 'entrance_exam_registrations.reregister')),
		count(*) FILTER (WHERE coalesce(after::text, '') || coalesce(before::text, '') ~* 'chetan|asha|rao')
		FROM audit_log WHERE resource_type = 'entrance_exam_registration'`).Scan(&reads, &writes, &leaks); err != nil {
		t.Fatal(err)
	}
	// writes: 5 created, 3 withdrawn, 2 registered again
	if reads < 10 || writes != 10 || leaks != 0 {
		t.Errorf("audit: reads %d (want >= 10), writes %d (want 10), rows with personal data %d", reads, writes, leaks)
	}
}

type entranceRegPage struct {
	Items []entranceReg
	Page  struct{ Total int }
}
