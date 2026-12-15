package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type ptmEventOut struct {
	ID, Title, Status              string
	SlotCount, BookedCount         int
	CancelCutoffHours, SlotMinutes int
}

type ptmBookingOut struct {
	ID, StudentID, StudentName, TeacherName, Status string
}

type ptmSlotOut struct{ ID, TeacherName string }

type ptmSchedOut struct {
	SlotID      string
	StudentName *string
}

func ptmEventBody(cutoff int, slots ...string) string {
	return fmt.Sprintf(`{"title":"Term 1 PTM","mode":"in_person","venue":"Hall","slotMinutes":10,"cancelCutoffHours":%d,"slots":[%s]}`, cutoff, strings.Join(slots, ","))
}

func ptmSlotBody(teacher string, at time.Time) string {
	return fmt.Sprintf(`{"teacherId":%q,"startsAt":%q}`, teacher, at.UTC().Format(time.RFC3339))
}

func ptmBook(slot, student string) string {
	return fmt.Sprintf(`{"slotId":%q,"studentId":%q}`, slot, student)
}

// TestPtmBookingFollowsTheRules: staff create meeting days (tenant-wide only); a parent lists and books slots of the
// teachers of their own child only, never another family's child, other parents' bookings stay invisible, a slot holds
// one booking even when two parents race for it, booking is idempotent, a child has one slot per teacher per day, and
// cancelling is the booker's alone and closed inside the cut-off.
func TestPtmBookingFollowsTheRules(t *testing.T) {
	s := newUsersStack(t)
	f := s.leaveFixture(t)
	alpha, tara, meera := s.tenant["alpha"], f.student["tara"], f.student["meera"]
	if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'cns') ON CONFLICT DO NOTHING`, alpha); err != nil {
		t.Fatal(err)
	}
	// meera sits in the same section as tara, so parent2 competes with parent1 for teacher C's slots
	if _, err := s.adm.Exec(bg, `INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id)
		SELECT tenant_id, $2::uuid, year_id, class_id, section_id FROM student_enrollments WHERE student_id = $1::uuid`, tara, meera); err != nil {
		t.Fatal(err)
	}
	parent1, parent2 := s.signIn(t, alphaHost, "parent1", password), s.signIn(t, alphaHost, "parent2", password)
	plain, admin := s.signIn(t, alphaHost, "plain", password), s.signIn(t, alphaHost, "admin", password)
	teacherC, teacherD := s.teacher(t, "teacherc", f.mapC), s.teacher(t, "teacherd", f.mapD)
	s.teacher(t, "teachere", f.mapC) // a second teacher of tara's section, for the race below
	betaAdmin := s.signIn(t, betaHost, "betaadmin", password)
	base := time.Now().Add(48 * time.Hour).Truncate(time.Minute)
	post := func(tok, path, body string) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, alphaHost, path, tok, body)
	}
	get := func(tok, path string) *httptest.ResponseRecorder {
		return s.do(http.MethodGet, alphaHost, path, tok, "")
	}

	// permission matrix: no permission 403; staff writes need a tenant-wide grant, so a teacher and a parent get 403
	for _, tok := range []string{plain, teacherC, parent1} {
		want(t, get(tok, "/ptm-events"), http.StatusForbidden, "")
		want(t, post(tok, "/ptm-events", ptmEventBody(24, ptmSlotBody(s.ids["teacherc"], base))), http.StatusForbidden, "")
		want(t, post(tok, "/ptm-events/"+tara+"/cancel", ""), http.StatusForbidden, "")
	}
	for _, tok := range []string{plain, teacherC} { // no booking permission
		want(t, get(tok, "/me/ptm-slots?studentId="+tara), http.StatusForbidden, "")
		want(t, get(tok, "/me/ptm-bookings"), http.StatusForbidden, "")
		want(t, post(tok, "/me/ptm-bookings", ptmBook(tara, tara)), http.StatusForbidden, "")
		want(t, post(tok, "/me/ptm-bookings/"+tara+"/cancel", ""), http.StatusForbidden, "")
	}
	want(t, get(plain, "/me/ptm-schedule"), http.StatusForbidden, "")
	want(t, get(parent1, "/me/ptm-schedule"), http.StatusForbidden, "")

	// creating a day: past slots, unknown teachers and overlapping slots are refused
	c, d, e := s.ids["teacherc"], s.ids["teacherd"], s.ids["teachere"]
	wantPtmField(t, post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(c, time.Now().Add(-time.Hour)))), "slot_past")
	wantPtmField(t, post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(tara, base))), "unknown_teacher")
	wantPtmField(t, post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(c, base), ptmSlotBody(c, base.Add(5*time.Minute)))), "slot_exists")
	want(t, post(admin, "/ptm-events", ptmEventBody(24)), http.StatusBadRequest, "")
	rec := post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(c, base), ptmSlotBody(c, base.Add(10*time.Minute)), ptmSlotBody(d, base), ptmSlotBody(e, base)))
	want(t, rec, http.StatusCreated, "")
	ev := decode[ptmEventOut](t, rec)
	if ev.SlotCount != 4 || ev.BookedCount != 0 || ev.Status != "open" || ev.CancelCutoffHours != 24 {
		t.Fatalf("event = %+v", ev)
	}
	want(t, post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(c, base.Add(5*time.Minute)))), http.StatusConflict, "slot_exists")
	// another institute's admin sees none of it and cannot cancel it
	want(t, s.do(http.MethodPost, betaHost, "/ptm-events/"+ev.ID+"/cancel", betaAdmin, ""), http.StatusNotFound, "not_found")
	if l := decode[struct{ Items []ptmEventOut }](t, s.do(http.MethodGet, betaHost, "/ptm-events", betaAdmin, "")); len(l.Items) != 0 {
		t.Fatalf("beta sees %d events", len(l.Items))
	}

	// the parent sees only the free slots of their child's teacher (C), never teacher D's, never for another family's child
	all := decode[struct{ Items []ptmSlotOut }](t, get(parent1, "/me/ptm-slots?studentId="+tara)).Items
	var slots []ptmSlotOut // teacher C's two slots in time order
	var eSlot string
	for _, x := range all {
		switch x.TeacherName {
		case "teacherc":
			slots = append(slots, x)
		case "teachere":
			eSlot = x.ID
		}
	}
	if len(all) != 3 || len(slots) != 2 || eSlot == "" {
		t.Fatalf("slots = %+v", all)
	}
	want(t, get(parent2, "/me/ptm-slots?studentId="+f.student["asha"]), http.StatusNotFound, "not_found")
	want(t, get(parent1, "/me/ptm-slots?studentId="+meera), http.StatusNotFound, "not_found")
	want(t, get(parent1, "/me/ptm-slots?studentId=nope"), http.StatusNotFound, "not_found")
	want(t, get(parent1, "/me/ptm-slots?studentId="+f.student["asha"]), http.StatusOK, "") // a linked child with no teacher slots: empty
	var dSlot string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM ptm_slots WHERE teacher_user_id = $1::uuid`, d).Scan(&dSlot); err != nil {
		t.Fatal(err)
	}
	// booking a slot of someone else's teacher, a child of another family, or an unknown slot is a 404
	want(t, post(parent1, "/me/ptm-bookings", ptmBook(dSlot, tara)), http.StatusNotFound, "not_found")
	want(t, post(parent1, "/me/ptm-bookings", ptmBook(slots[0].ID, meera)), http.StatusNotFound, "not_found")
	want(t, post(parent2, "/me/ptm-bookings", ptmBook(slots[0].ID, tara)), http.StatusNotFound, "not_found")
	want(t, post(parent1, "/me/ptm-bookings", ptmBook("00000000-0000-0000-0000-000000000000", tara)), http.StatusNotFound, "not_found")

	// the first booking is 201, the same again is 200 with the same booking; a second slot with the same teacher is refused
	rec = post(parent1, "/me/ptm-bookings", ptmBook(slots[0].ID, tara))
	want(t, rec, http.StatusCreated, "")
	b1 := decode[ptmBookingOut](t, rec)
	if b1.Status != "booked" || b1.StudentName != "tara" || b1.TeacherName != "teacherc" {
		t.Fatalf("booking = %+v", b1)
	}
	if again := post(parent1, "/me/ptm-bookings", ptmBook(slots[0].ID, tara)); again.Code != http.StatusOK || decode[ptmBookingOut](t, again).ID != b1.ID {
		t.Fatalf("repeat = %d %s", again.Code, again.Body)
	}
	want(t, post(parent1, "/me/ptm-bookings", ptmBook(slots[1].ID, tara)), http.StatusConflict, "already_booked")
	// the slot is no longer offered, and parent2 (a competitor for the last slot) sees nobody else's booking
	if got := decode[struct{ Items []ptmSlotOut }](t, get(parent2, "/me/ptm-slots?studentId="+meera)).Items; len(got) != 2 {
		t.Fatalf("parent2 slots = %+v", got)
	}
	if got := decode[struct{ Items []ptmBookingOut }](t, get(parent2, "/me/ptm-bookings")).Items; len(got) != 0 {
		t.Fatalf("parent2 sees %+v", got)
	}
	want(t, post(parent2, "/me/ptm-bookings/"+b1.ID+"/cancel", ""), http.StatusNotFound, "not_found")
	// a taken slot is 409 for the other family's child, whose slot list no longer offered it
	want(t, post(parent2, "/me/ptm-bookings", ptmBook(slots[0].ID, meera)), http.StatusConflict, "slot_taken")

	// the teacher sees their own slots, with the booked child's name only; teacher D sees theirs, empty
	sched := decode[struct{ Items []ptmSchedOut }](t, get(teacherC, "/me/ptm-schedule")).Items
	if len(sched) != 2 || sched[0].StudentName == nil || *sched[0].StudentName != "tara" || sched[1].StudentName != nil {
		t.Fatalf("teacher C schedule = %+v", sched)
	}
	if got := decode[struct{ Items []ptmSchedOut }](t, get(teacherD, "/me/ptm-schedule")).Items; len(got) != 1 || got[0].StudentName != nil {
		t.Fatalf("teacher D schedule = %+v", got)
	}

	// two parents race for teacher E's only slot, each for a child who has no slot with E yet: one 201, the DB holds
	// one booking, nobody gets a 5xx
	var wg sync.WaitGroup
	codes := make(chan int, 12)
	for i := 0; i < 6; i++ {
		for _, p := range []struct{ tok, kid string }{{parent1, tara}, {parent2, meera}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes <- post(p.tok, "/me/ptm-bookings", ptmBook(eSlot, p.kid)).Code
			}()
		}
	}
	wg.Wait()
	close(codes)
	created := 0
	for c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusOK && c != http.StatusConflict {
			t.Fatalf("race answered %d", c)
		}
	}
	var live int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM ptm_bookings WHERE slot_id = $1::uuid AND status = 'booked'`, eSlot).Scan(&live); err != nil || live != 1 || created != 1 {
		t.Fatalf("live bookings = %d, created = %d, %v; want 1 and 1", live, created, err)
	}

	// cancelling: only the booker, repeatable; then the slot is free again and parent2's child may take it
	if _, err := s.adm.Exec(bg, `UPDATE ptm_bookings SET booked_by = $2::uuid WHERE id = $1::uuid`, b1.ID, s.ids["parent2"]); err != nil {
		t.Fatal(err)
	}
	want(t, post(parent1, "/me/ptm-bookings/"+b1.ID+"/cancel", ""), http.StatusForbidden, "permission_denied")
	if _, err := s.adm.Exec(bg, `UPDATE ptm_bookings SET booked_by = $2::uuid WHERE id = $1::uuid`, b1.ID, s.ids["parent1"]); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rec = post(parent1, "/me/ptm-bookings/"+b1.ID+"/cancel", "")
		want(t, rec, http.StatusOK, "")
		if decode[ptmBookingOut](t, rec).Status != "cancelled" {
			t.Fatalf("cancel = %s", rec.Body)
		}
	}
	want(t, post(parent2, "/me/ptm-bookings", ptmBook(slots[0].ID, meera)), http.StatusCreated, "")
	want(t, post(parent1, "/me/ptm-bookings", ptmBook(slots[0].ID, tara)), http.StatusConflict, "slot_taken")
	want(t, post(parent1, "/me/ptm-bookings/"+b1.ID+"/cancel", ""), http.StatusOK, "") // still a repeat, not an error

	// inside the cut-off a booking cannot be cancelled online
	rec = post(admin, "/ptm-events", ptmEventBody(24, ptmSlotBody(c, base.Add(-47*time.Hour))))
	want(t, rec, http.StatusCreated, "")
	var soon string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM ptm_slots WHERE event_id = $1::uuid`, decode[ptmEventOut](t, rec).ID).Scan(&soon); err != nil {
		t.Fatal(err)
	}
	rec = post(parent1, "/me/ptm-bookings", ptmBook(soon, tara))
	want(t, rec, http.StatusCreated, "")
	want(t, post(parent1, "/me/ptm-bookings/"+decode[ptmBookingOut](t, rec).ID+"/cancel", ""), http.StatusConflict, "too_late")

	// cancelling the day cancels its bookings, is repeatable, and the slots are no longer offered or bookable
	for i := 0; i < 2; i++ {
		rec = post(admin, "/ptm-events/"+ev.ID+"/cancel", "")
		want(t, rec, http.StatusOK, "")
		if got := decode[ptmEventOut](t, rec); got.Status != "cancelled" || got.BookedCount != 0 {
			t.Fatalf("cancelled event = %+v", got)
		}
	}
	want(t, post(parent2, "/me/ptm-bookings", ptmBook(slots[0].ID, meera)), http.StatusConflict, "event_cancelled")
	if got := decode[struct{ Items []ptmSlotOut }](t, get(parent1, "/me/ptm-slots?studentId="+tara)).Items; len(got) != 0 {
		t.Fatalf("slots of a cancelled day = %+v", got)
	}

	// audited: each mutation and each read of names
	for _, a := range []string{"cns.ptm_schedules.create", "cns.ptm_schedules.edit", "slf.ptm_booking.create", "slf.ptm_booking.cancel", "cns.ptms.read"} {
		var n int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1`, a).Scan(&n); err != nil || n == 0 {
			t.Errorf("no audit row for %s (%v)", a, err)
		}
	}
	// the Counseling module off: the parent's screens do not exist (404)
	if _, err := s.adm.Exec(bg, `DELETE FROM tenant_modules WHERE tenant_id = $1 AND module_code = 'cns'`, alpha); err != nil {
		t.Fatal(err)
	}
	want(t, get(parent1, "/me/ptm-slots?studentId="+tara), http.StatusNotFound, "")
	want(t, get(parent1, "/me/ptm-bookings"), http.StatusNotFound, "")
}

func wantPtmField(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()
	want(t, rec, http.StatusBadRequest, "validation_failed")
	fieldCode(t, rec.Body.String(), code)
}
