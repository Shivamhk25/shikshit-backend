package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
)

type staffDayOut struct {
	NotesVisible bool `json:"notesVisible"`
	Counters     struct {
		Everybody, NotMarked, Present, Late, Absent, HalfDay, OnLeave, OfficialDuty int
	} `json:"counters"`
	Items []struct {
		UserID   string  `json:"userId"`
		Name     string  `json:"name"`
		Status   *string `json:"status"`
		Note     *string `json:"note"`
		MarkedBy *string `json:"markedBy"`
	} `json:"items"`
}

type staffSaveOut struct{ Created, Updated, Unchanged int }

type staffSummaryOut struct {
	Items []struct {
		UserID                        string `json:"userId"`
		Marked, Present, Late, Absent int
	} `json:"items"`
}

func (d staffDayOut) status(user string) string {
	for _, it := range d.Items {
		if it.UserID == user && it.Status != nil {
			return *it.Status
		}
	}
	return ""
}

func staffRows(parts ...string) string {
	return `[` + strings.Join(parts, ",") + `]`
}

func staffRow(user, status, note string) string {
	if note == "" {
		return `{"userId":"` + user + `","status":"` + status + `"}`
	}
	return `{"userId":"` + user + `","status":"` + status + `","note":"` + note + `"}`
}

// TestStaffAttendanceAccessRulesAndAudit covers the permission matrix (anonymous, no role, class-section teacher,
// view only, marker without edit, editor), the module switch, who counts as staff, the all-or-nothing save, the edit
// rule with before/after audit, the note permission, data_access_log reads, the month summary and tenant isolation.
func TestStaffAttendanceAccessRulesAndAudit(t *testing.T) {
	s := newUsersStack(t)
	alpha, beta := s.tenant["alpha"], s.tenant["beta"]
	admin := s.signIn(t, alphaHost, "admin", password)
	betaAdmin := s.signIn(t, betaHost, "betaadmin", password)
	plain := s.signIn(t, alphaHost, "plain", password)
	viewer := s.trUser(t, "satview", map[string]string{"att.staff_attendance.view": "tenant"})
	marker := s.trUser(t, "satmark", map[string]string{"att.staff_attendance.view": "tenant", "att.staff_attendance.create": "tenant"})
	editor := s.trUser(t, "satedit", map[string]string{"att.staff_attendance.view": "tenant", "att.staff_attendance.create": "tenant",
		"att.staff_attendance.edit": "tenant", "att.staff_attendance_notes.view": "tenant"})
	teacher := s.trUser(t, "satteacher", map[string]string{"att.staff_attendance.view": "class_section", "att.staff_attendance.create": "class_section"})
	const day, path = "2026-12-01", "/staff-attendances/day"
	get := func(string) string { return path + "?date=" + day }

	// module off: the institute has not bought attendance
	want(t, s.do(http.MethodGet, alphaHost, get(admin), admin, ""), http.StatusNotFound, "")
	for _, id := range []string{alpha, beta} {
		if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'att')`, id); err != nil {
			t.Fatal(err)
		}
	}

	// permission matrix
	want(t, s.do(http.MethodGet, alphaHost, get(""), "", ""), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodGet, alphaHost, get(plain), plain, ""), http.StatusForbidden, "")
	want(t, s.do(http.MethodGet, alphaHost, get(teacher), teacher, ""), http.StatusForbidden, "") // class-section grant never reaches HR data
	want(t, s.do(http.MethodPut, alphaHost, path, teacher, `{"date":"`+day+`","rows":[]}`), http.StatusForbidden, "")
	want(t, s.do(http.MethodGet, alphaHost, get(viewer), viewer, ""), http.StatusOK, "")
	want(t, s.do(http.MethodPut, alphaHost, path, viewer, `{"date":"`+day+`","rows":`+staffRows(staffRow(s.ids["plain"], "present", ""))+`}`), http.StatusForbidden, "")
	want(t, s.do(http.MethodGet, alphaHost, "/staff-attendances/summary?month=2026-12", plain, ""), http.StatusForbidden, "")

	// who is staff: a parent account, a disabled user and another institute's user are not
	if _, err := s.adm.Exec(bg, `INSERT INTO users (tenant_id, username, display_name, status, person_type, person_id) VALUES ($1, 'satparent', 'Sat Parent', 'active', 'guardian', gen_random_uuid())`, alpha); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'satgone', 'Sat Gone', 'disabled')`, alpha); err != nil {
		t.Fatal(err)
	}
	var parentID, goneID string
	_ = s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE username = 'satparent'`).Scan(&parentID)
	_ = s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE username = 'satgone'`).Scan(&goneID)
	var wantStaff int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM users WHERE tenant_id = $1 AND status = 'active' AND deleted_at IS NULL AND COALESCE(person_type, 'staff') = 'staff'`, alpha).Scan(&wantStaff); err != nil {
		t.Fatal(err)
	}
	d0 := decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(admin), admin, ""))
	if d0.Counters.Everybody != wantStaff || d0.Counters.NotMarked != wantStaff || len(d0.Items) != wantStaff {
		t.Fatalf("empty day: %+v, want %d staff all not marked", d0.Counters, wantStaff)
	}
	for _, it := range d0.Items {
		if it.UserID == parentID || it.UserID == goneID || it.UserID == s.ids["betaadmin"] {
			t.Errorf("%s listed as staff", it.Name)
		}
	}

	// all or nothing: one bad row writes nothing, and every problem is listed
	bad := `{"date":"` + day + `","rows":` + staffRows(staffRow(s.ids["plain"], "present", ""), staffRow(s.ids["manager"], "holiday", ""), staffRow(s.ids["plain"], "late", "")) + `}`
	rec := s.do(http.MethodPut, alphaHost, path, marker, bad)
	want(t, rec, http.StatusBadRequest, "")
	for _, f := range []string{"invalid_status", "duplicate_user", "rows[" + s.ids["manager"] + "].status", "rows[" + s.ids["plain"] + "].userId"} {
		if !strings.Contains(rec.Body.String(), f) {
			t.Errorf("error list lacks %s: %s", f, rec.Body)
		}
	}
	// a parent account is not staff; the good row beside it is not written either
	rec = s.do(http.MethodPut, alphaHost, path, marker, `{"date":"`+day+`","rows":`+staffRows(staffRow(s.ids["plain"], "present", ""), staffRow(parentID, "present", ""), staffRow(goneID, "present", ""))+`}`)
	want(t, rec, http.StatusBadRequest, "")
	for _, f := range []string{"rows[" + parentID + "].userId", "rows[" + goneID + "].userId", "not_staff"} {
		if !strings.Contains(rec.Body.String(), f) {
			t.Errorf("error list lacks %s: %s", f, rec.Body)
		}
	}
	// another institute's user is "not staff" here
	want(t, s.do(http.MethodPut, alphaHost, path, marker, `{"date":"`+day+`","rows":`+staffRows(staffRow(s.ids["betaadmin"], "present", ""))+`}`), http.StatusBadRequest, "")
	want(t, s.do(http.MethodPut, alphaHost, path, marker, `{"date":"2026-13-45","rows":`+staffRows(staffRow(s.ids["plain"], "present", ""))+`}`), http.StatusBadRequest, "")
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM staff_attendance_entries`).Scan(&n)
	if n != 0 {
		t.Fatalf("a refused save wrote %d rows", n)
	}

	// create, idempotent re-save, and the edit rule
	const secret = "ZZ-NOTE-SECRET"
	first := staffRows(staffRow(s.ids["plain"], "present", ""), staffRow(s.ids["manager"], "absent", secret))
	rec = s.do(http.MethodPut, alphaHost, path, marker, `{"date":"`+day+`","rows":`+first+`}`)
	want(t, rec, http.StatusOK, "")
	if r := decode[staffSaveOut](t, rec); r.Created != 2 || r.Updated != 0 || r.Unchanged != 0 {
		t.Fatalf("first save = %+v", r)
	}
	rec = s.do(http.MethodPut, alphaHost, path, marker, `{"date":"`+day+`","rows":`+first+`}`)
	want(t, rec, http.StatusOK, "")
	if r := decode[staffSaveOut](t, rec); r.Created != 0 || r.Updated != 0 || r.Unchanged != 2 {
		t.Fatalf("same save again = %+v", r)
	}
	// a marker without edit may not change a saved mark, and then nothing in the save is written
	mixed := staffRows(staffRow(s.ids["plain"], "late", ""), staffRow(s.ids["rolemgr"], "present", ""))
	want(t, s.do(http.MethodPut, alphaHost, path, marker, `{"date":"`+day+`","rows":`+mixed+`}`), http.StatusForbidden, "edit_required")
	d := decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(marker), marker, ""))
	if d.status(s.ids["plain"]) != "present" || d.status(s.ids["rolemgr"]) != "" {
		t.Fatalf("refused change leaked: plain=%q rolemgr=%q", d.status(s.ids["plain"]), d.status(s.ids["rolemgr"]))
	}
	rec = s.do(http.MethodPut, alphaHost, path, editor, `{"date":"`+day+`","rows":`+mixed+`}`)
	want(t, rec, http.StatusOK, "")
	if r := decode[staffSaveOut](t, rec); r.Created != 1 || r.Updated != 1 {
		t.Fatalf("editor save = %+v", r)
	}

	// audit: before and after status, and never the note text
	var before, after, action string
	if err := s.adm.QueryRow(bg, `SELECT action, before::text, after::text FROM audit_log WHERE action = 'staff_attendance.change'`).Scan(&action, &before, &after); err != nil {
		t.Fatalf("no change audit row: %v", err)
	}
	if !strings.Contains(before, `"present"`) || !strings.Contains(after, `"late"`) {
		t.Errorf("audit before %s after %s", before, after)
	}
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'staff_attendance.%' AND (before::text LIKE '%'||$1||'%' OR after::text LIKE '%'||$1||'%')`, secret).Scan(&n)
	if n != 0 {
		t.Errorf("%d audit rows hold the note text", n)
	}
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'staff_attendance.mark'`).Scan(&n)
	if n != 3 {
		t.Errorf("mark audit rows = %d, want 3", n)
	}

	// notes only for the note permission
	if d := decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(marker), marker, "")); d.NotesVisible {
		t.Error("marker sees notes")
	} else {
		for _, it := range d.Items {
			if it.Note != nil {
				t.Errorf("note leaked to marker: %s", *it.Note)
			}
		}
	}
	d = decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(editor), editor, ""))
	var seen bool
	for _, it := range d.Items {
		seen = seen || (it.Note != nil && *it.Note == secret)
	}
	if !d.NotesVisible || !seen {
		t.Error("editor does not see the note")
	}
	if d.Counters.Late != 1 || d.Counters.Absent != 1 || d.Counters.Present != 1 || d.Counters.NotMarked != wantStaff-3 || d.Counters.Everybody != wantStaff {
		t.Errorf("counters = %+v", d.Counters)
	}

	// every read of the day sheet and the summary is in data_access_log, by the reader
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE resource_type = 'staff_attendance' AND user_id = $1`, s.ids["satedit"]).Scan(&n)
	if n != 1 {
		t.Errorf("editor reads logged = %d, want 1", n)
	}
	var fields []string
	_ = s.adm.QueryRow(bg, `SELECT fields FROM data_access_log WHERE user_id = $1`, s.ids["satedit"]).Scan(&fields)
	if !strings.Contains(strings.Join(fields, ","), "note") {
		t.Errorf("editor read fields = %v, want note included", fields)
	}
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE user_id = $1 AND NOT ('note' = ANY(fields))`, s.ids["satmark"]).Scan(&n)
	if n != 2 {
		t.Errorf("marker reads without note logged = %d, want 2", n)
	}

	// month summary
	sum := decode[staffSummaryOut](t, s.do(http.MethodGet, alphaHost, "/staff-attendances/summary?month=2026-12", editor, ""))
	for _, it := range sum.Items {
		switch it.UserID {
		case s.ids["plain"]:
			if it.Marked != 1 || it.Late != 1 || it.Present != 0 {
				t.Errorf("plain summary = %+v", it)
			}
		case s.ids["manager"]:
			if it.Marked != 1 || it.Absent != 1 {
				t.Errorf("manager summary = %+v", it)
			}
		}
	}
	if len(sum.Items) != wantStaff {
		t.Errorf("summary lists %d, want %d", len(sum.Items), wantStaff)
	}
	if other := decode[staffSummaryOut](t, s.do(http.MethodGet, alphaHost, "/staff-attendances/summary?month=2026-11", editor, "")); len(other.Items) != wantStaff {
		t.Error("other month")
	} else {
		for _, it := range other.Items {
			if it.Marked != 0 {
				t.Errorf("November has a mark: %+v", it)
			}
		}
	}
	want(t, s.do(http.MethodGet, alphaHost, "/staff-attendances/summary?month=2026-1", editor, ""), http.StatusBadRequest, "")

	// role filter
	var roleID string
	_ = s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'r_satedit'`, alpha).Scan(&roleID)
	if f := decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(editor)+"&roleId="+roleID, editor, "")); len(f.Items) != 1 || f.Items[0].UserID != s.ids["satedit"] {
		t.Errorf("role filter = %+v", f.Items)
	}
	if f := decode[staffDayOut](t, s.do(http.MethodGet, alphaHost, get(editor)+"&q=satview", editor, "")); len(f.Items) != 1 {
		t.Errorf("search = %d items", len(f.Items))
	}

	// tenant isolation: beta sees its own staff and none of alpha's marks
	b := decode[staffDayOut](t, s.do(http.MethodGet, betaHost, get(betaAdmin), betaAdmin, ""))
	if b.Counters.Everybody != 1 || b.Counters.NotMarked != 1 {
		t.Errorf("beta day = %+v", b.Counters)
	}
}
