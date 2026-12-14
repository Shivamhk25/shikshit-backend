package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestTheCaptureRosterShowsApprovedLeave: a student with an approved leave request covering the day is marked
// onApprovedLeave on the teacher's roster; pending, rejected and withdrawn requests, and other days, are not.
func TestTheCaptureRosterShowsApprovedLeave(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	d := func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	year := mk("/academic-years", fmt.Sprintf(`{"code":"Y1","name":"This year","startDate":%q,"endDate":%q}`, d(-300), d(60)))
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	sec := mk("/sections", `{"code":"A","name":"Section A"}`)
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	kids := map[string]string{}
	for _, name := range []string{"Approved", "Pending", "Rejected", "Withdrawn", "Other"} {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, "R-"+name, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, year, class, sec))
		kids[name] = kid
	}
	leave := func(kid, first, last, status string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `WITH ar AS (INSERT INTO student_absence_reports (tenant_id, student_id, reason, first_day_away, last_day_away)
				VALUES ($1, $2::uuid, 'Leave', $3::date, $4::date) RETURNING id)
			INSERT INTO student_leave_requests (tenant_id, student_id, absence_report_id, first_day_away, last_day_away, reason, status, requested_by)
			SELECT $1, $2::uuid, ar.id, $3::date, $4::date, 'Leave', $5, (SELECT id FROM users WHERE username = 'boss' AND tenant_id = $1) FROM ar`,
			s.tenantID, kid, first, last, status); err != nil {
			t.Fatal(err)
		}
	}
	leave(kids["Approved"], d(-1), d(1), "approved")
	leave(kids["Pending"], d(0), d(0), "pending")
	leave(kids["Rejected"], d(0), d(0), "rejected")
	leave(kids["Withdrawn"], d(0), d(0), "withdrawn")
	leave(kids["Other"], d(2), d(3), "approved")

	roster := func(date string) map[string]bool {
		t.Helper()
		rec := s.call("GET", fmt.Sprintf("/capture-attendance?yearId=%s&classId=%s&sectionId=%s&date=%s", year, class, sec, date), boss, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("roster = %d %s", rec.Code, rec.Body)
		}
		out := map[string]bool{}
		for _, st := range decode[struct {
			Students []struct {
				Name            string
				OnApprovedLeave bool
			}
		}](t, rec).Students {
			out[st.Name] = st.OnApprovedLeave
		}
		return out
	}
	got := roster(d(0))
	for name, want := range map[string]bool{"Approved": true, "Pending": false, "Rejected": false, "Withdrawn": false, "Other": false} {
		if got[name] != want {
			t.Errorf("today %s onApprovedLeave = %v, want %v", name, got[name], want)
		}
	}
	if got := roster(d(2)); !got["Other"] || got["Approved"] {
		t.Errorf("day +2 = %v", got)
	}
}
