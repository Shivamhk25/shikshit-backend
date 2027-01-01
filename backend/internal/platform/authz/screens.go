package authz

import "strings"

// Screen is a screen the server may offer. The server sends only ids and labels; each client resolves the id in its
// own registry, so a screen an old app does not know is skipped instead of breaking it.
type Screen struct {
	ID         string
	Label      string
	Icon       string
	Order      int
	Permission string // required to see it; empty = any signed-in user
	Module     string // institute module it belongs to; empty = always available
	MobileTab  bool   // candidate for the mobile bottom tab bar
	// TenantWide hides the screen unless the user's scope for the permission's resource covers the whole institute.
	// It mirrors an API guard for personal data that does not yet narrow records by a smaller scope, so a user who
	// would only get an error is not offered the screen.
	TenantWide bool
	// NarrowScope, with TenantWide, also offers the screen to a user whose every scope for the resource is of this
	// type ("class_section"), because the API narrows the records to those assignments.
	NarrowScope string
}

// Screens is the catalog, in display order. Grow it as modules ship; ids must match the client registries.
var Screens = []Screen{
	{ID: "home", Label: "Home", Icon: "home", Order: 1, MobileTab: true},
	{ID: "onboarding", Label: "Onboarding", Icon: "upload", Order: 2, Permission: "onb.workspace.view", Module: "onb"},
	// The control tower shows the whole institute's readiness, so it is tenant-wide only (the API refuses a narrower grant).
	{ID: "control_tower", Label: "Control tower", Icon: "gauge", Order: 3, Permission: "onb.control_tower.view", Module: "onb", TenantWide: true},
	// The go-live gate is the Admin's and Principal's decision for the whole institute, so it is tenant-wide only.
	{ID: "go_live", Label: "Go-live", Icon: "rocket", Order: 4, Permission: "onb.golive.view", Module: "onb", TenantWide: true},
	{ID: "rooms", Label: "Rooms", Icon: "door-open", Order: 20, Permission: "aca.rooms.view", Module: "aca"},
	{ID: "academic_years", Label: "Academic years", Icon: "calendar", Order: 21, Permission: "aca.academic_years.view", Module: "aca"},
	{ID: "academic_terms", Label: "Terms", Icon: "calendar-range", Order: 22, Permission: "aca.academic_terms.view", Module: "aca"},
	// Year rollover sits with the academic years it works on. It is for the person who sets up the next year, so it is
	// tenant-wide only: the API refuses any narrower grant.
	{ID: "year_rollover", Label: "Year rollover", Icon: "calendar-sync", Order: 22, Permission: "ten.year_rollover.view", Module: "ten", TenantWide: true},
	{ID: "entity_configs", Label: "Entity configs", Icon: "list-checks", Order: 22, Permission: "ten.entity_configs.view", Module: "ten"},
	{ID: "classes", Label: "Classes", Icon: "layers", Order: 23, Permission: "aca.classes.view", Module: "aca"},
	{ID: "sections", Label: "Sections", Icon: "columns", Order: 24, Permission: "aca.sections.view", Module: "aca"},
	{ID: "subjects", Label: "Subjects", Icon: "book-open", Order: 25, Permission: "aca.subjects.view", Module: "aca"},
	{ID: "school_divisions", Label: "School divisions", Icon: "building", Order: 26, Permission: "aca.school_divisions.view", Module: "aca"},
	{ID: "campuses", Label: "Campuses", Icon: "map-pin", Order: 27, Permission: "aca.campuses.view", Module: "aca"},
	{ID: "holidays", Label: "Holidays", Icon: "sun", Order: 28, Permission: "aca.holiday_calendars.view", Module: "aca"},
	{ID: "calendar_events", Label: "Academic calendar", Icon: "calendar-days", Order: 29, Permission: "aca.academic_calendars.view", Module: "aca"},
	{ID: "elective_groups", Label: "Elective groups", Icon: "git-branch", Order: 30, Permission: "aca.elective_groups.view", Module: "aca"},
	{ID: "class_section_mappings", Label: "Class sections", Icon: "grid", Order: 31, Permission: "aca.class_section_mappings.view", Module: "aca"},
	{ID: "subject_class_mappings", Label: "Class subjects", Icon: "list-checks", Order: 32, Permission: "aca.subject_class_mappings.view", Module: "aca"},
	{ID: "textbooks", Label: "Textbooks", Icon: "book", Order: 33, Permission: "aca.textbooks.view", Module: "aca"},
	{ID: "textbook_chapters", Label: "Textbook chapters", Icon: "list", Order: 34, Permission: "aca.textbook_chapters.view", Module: "aca"},
	// Staff duties: school masters, read school-wide like rooms; no personal data beyond a staff member's name.
	{ID: "duty_types", Label: "Duty types", Icon: "badge-check", Order: 34, Permission: "aca.duty_types.view", Module: "aca"},
	{ID: "duty_rosters", Label: "Duty rosters", Icon: "calendar-clock", Order: 34, Permission: "aca.duty_rosters.view", Module: "aca"},
	{ID: "duty_assignments", Label: "Duty assignments", Icon: "user-check", Order: 34, Permission: "aca.duty_assignments.view", Module: "aca"},
	// a teacher sees the diary of their own class sections (the API narrows it), so the screen is offered to them too
	{ID: "daily_diary", Label: "Daily diary", Icon: "notebook-pen", Order: 34, Permission: "aca.daily_diary.view", Module: "aca", TenantWide: true, NarrowScope: "class_section"},
	{ID: "enquiries", Label: "Enquiries", Icon: "inbox", Order: 35, Permission: "adm.enquiry.view", Module: "adm", TenantWide: true},
	{ID: "enquiry_discussions", Label: "Enquiry discussions", Icon: "message-square", Order: 36, Permission: "adm.enquiry_discussions.view", Module: "adm", TenantWide: true},
	{ID: "registrations", Label: "Registrations", Icon: "file-user", Order: 37, Permission: "adm.student_registrations.view", Module: "adm", TenantWide: true},
	{ID: "admissions", Label: "Admissions", Icon: "user-check", Order: 38, Permission: "adm.admissions.view", Module: "adm", TenantWide: true},
	{ID: "admission_insights", Label: "Admission insights", Icon: "bar-chart-3", Order: 39, Permission: "adm.admission_insights.view", Module: "adm", TenantWide: true},
	{ID: "students", Label: "Students", Icon: "graduation-cap", Order: 40, Permission: "stu.students.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "student_enrollments", Label: "Enrollments", Icon: "clipboard-list", Order: 41, Permission: "stu.students.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "guardians", Label: "Guardians", Icon: "users", Order: 42, Permission: "stu.students.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "student_guardians", Label: "Student guardians", Icon: "link", Order: 43, Permission: "stu.students.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "student_identity", Label: "Student identity", Icon: "id-card", Order: 44, Permission: "stu.student_identity.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "student_addresses", Label: "Student addresses", Icon: "map-pin", Order: 44, Permission: "stu.student_addresses.view", Module: "stu", TenantWide: true},
	{ID: "student_conduct", Label: "Student conduct", Icon: "shield-alert", Order: 44, Permission: "stu.student_conduct.view", Module: "stu", TenantWide: true},
	{ID: "student_electives", Label: "Student electives", Icon: "list-checks", Order: 45, Permission: "stu.student_electives.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "elective_changes", Label: "Elective changes", Icon: "repeat", Order: 46, Permission: "stu.student_elective_approvals.view", Module: "stu", TenantWide: true, NarrowScope: "class_section"},
	{ID: "promotions", Label: "Promotions", Icon: "trending-up", Order: 45, Permission: "stu.student_promotions.view", Module: "stu", TenantWide: true},
	{ID: "transfers", Label: "Transfers", Icon: "arrow-right-left", Order: 46, Permission: "stu.student_transfers.view", Module: "stu", TenantWide: true},
	{ID: "student_pauses", Label: "Pauses", Icon: "pause-circle", Order: 47, Permission: "stu.student_pauses.view", Module: "stu", TenantWide: true},
	{ID: "alumni", Label: "Alumni", Icon: "graduation-cap", Order: 48, Permission: "stu.alumni.view", Module: "stu", TenantWide: true},
	{ID: "fee_categories", Label: "Fee categories", Icon: "folder-tree", Order: 55, Permission: "fee.fee_category.view", Module: "fee"},
	{ID: "fee_types", Label: "Fee types", Icon: "receipt", Order: 56, Permission: "fee.fee_types.view", Module: "fee"},
	{ID: "concession_types", Label: "Concession types", Icon: "badge-percent", Order: 57, Permission: "fee.concession_types.view", Module: "fee"},
	{ID: "fee_schedules", Label: "Fee schedules", Icon: "calendar-clock", Order: 58, Permission: "fee.fee_schedules.view", Module: "fee"},
	{ID: "late_fee_rules", Label: "Late fee rules", Icon: "alarm-clock", Order: 59, Permission: "fee.late_fee_rules.view", Module: "fee"},
	{ID: "fee_structures", Label: "Fee structures", Icon: "table", Order: 59, Permission: "fee.fee_structures.view", Module: "fee"},
	{ID: "student_concessions", Label: "Student concessions", Icon: "hand-coins", Order: 59, Permission: "fee.student_concessions.view", Module: "fee", TenantWide: true},
	{ID: "fee_collection", Label: "Fee collection", Icon: "wallet", Order: 54, Permission: "fee.fee_collection.view", Module: "fee", TenantWide: true},
	{ID: "student_fee_elections", Label: "Student fee elections", Icon: "list-checks", Order: 59, Permission: "fee.student_fee_elections.view", Module: "fee", TenantWide: true},
	{ID: "payments", Label: "Payments", Icon: "banknote", Order: 54, Permission: "fee.payments.view", Module: "fee", TenantWide: true},
	{ID: "payment_refunds", Label: "Payment refunds", Icon: "undo-2", Order: 54, Permission: "fee.payment_refunds.view", Module: "fee", TenantWide: true},
	{ID: "student_fee_collection_registers", Label: "Fee collection register", Icon: "notebook-tabs", Order: 54, Permission: "fee.student_fee_collection_register.view", Module: "fee", TenantWide: true},
	{ID: "registration_payments", Label: "Registration payments", Icon: "file-check", Order: 54, Permission: "fee.registration_payments.view", Module: "fee", TenantWide: true},
	{ID: "payment_declarations", Label: "Payment declarations", Icon: "inbox", Order: 54, Permission: "fee.payment_declarations.view", Module: "fee", TenantWide: true},
	{ID: "payment_gateway_status", Label: "Online payments", Icon: "globe", Order: 54, Permission: "fee.payment_gateway_status.view", Module: "fee", TenantWide: true},
	{ID: "transport_fees", Label: "Transport fees", Icon: "bus", Order: 59, Permission: "fee.transport_fees.view", Module: "fee"},
	{ID: "fee_insights", Label: "Fee insights", Icon: "chart-pie", Order: 53, Permission: "fee.fee_insights.view", Module: "fee", TenantWide: true},
	{ID: "capture_attendance", Label: "Capture attendance", Icon: "user-check", Order: 49, Permission: "att.capture_attendance.view", Module: "att", TenantWide: true, NarrowScope: "class_section"},
	{ID: "attendance_insights", Label: "Attendance insights", Icon: "bar-chart-3", Order: 49, Permission: "att.attendance_insights.view", Module: "att", TenantWide: true, NarrowScope: "class_section"},
	{ID: "attendance_registers", Label: "Attendance registers", Icon: "clipboard-list", Order: 51, Permission: "att.attendance_registers.view", Module: "att"},
	{ID: "attendance_statuses", Label: "Attendance statuses", Icon: "list-checks", Order: 50, Permission: "att.attendance_statuses.view", Module: "att"},
	{ID: "student_absences", Label: "Student absences", Icon: "user-x", Order: 52, Permission: "att.student_absences.view", Module: "att", TenantWide: true, NarrowScope: "class_section"},
	{ID: "examination_types", Label: "Examination types", Icon: "list-ordered", Order: 53, Permission: "exm.examination_types.view", Module: "exm"},
	{ID: "grade_scales", Label: "Grade scales", Icon: "award", Order: 53, Permission: "exm.grade_scales.view", Module: "exm"},
	// examinations of a teacher's own class sections only (the API narrows the list)
	{ID: "examinations", Label: "Examinations", Icon: "file-pen-line", Order: 53, Permission: "exm.examinations.view", Module: "exm", TenantWide: true, NarrowScope: "class_section"},
	{ID: "entrance_exams", Label: "Entrance exams", Icon: "clipboard-list", Order: 53, Permission: "exm.entrance_exams.view", Module: "exm"},
	// the classes each entrance exam is for (web only: configuration)
	{ID: "entrance_exam_mapping", Label: "Entrance exam mapping", Icon: "git-merge", Order: 53, Permission: "exm.entrance_exam_mapping.view", Module: "exm"},
	// the applicants registered for each entrance exam, with their roll numbers (EXM-09)
	{ID: "entrance_exam_registrations", Label: "Entrance exam registrations", Icon: "users", Order: 53, Permission: "exm.entrance_exam_registrations.view", Module: "exm"},
	{ID: "assignments", Label: "Assignments", Icon: "notebook-pen", Order: 53, Permission: "asg.assignments.view", Module: "asg", TenantWide: true, NarrowScope: "class_section"},
	{ID: "assignment_submissions", Label: "Assignment submissions", Icon: "inbox", Order: 53, Permission: "asg.assignment_submissions.view", Module: "asg", TenantWide: true, NarrowScope: "class_section"},
	{ID: "assignment_insights", Label: "Assignment insights", Icon: "chart-column", Order: 53, Permission: "asg.assignment_insights.view", Module: "asg", TenantWide: true, NarrowScope: "class_section"},
	{ID: "certificate_templates", Label: "Certificate templates", Icon: "scroll-text", Order: 66, Permission: "crt.certificate_templates.view", Module: "crt"},
	{ID: "print_templates", Label: "Print templates", Icon: "printer", Order: 67, Permission: "crt.print_templates.view", Module: "crt"},
	{ID: "report_card_templates", Label: "Report card templates", Icon: "file-spreadsheet", Order: 68, Permission: "crt.report_card_templates.view", Module: "crt"},
	{ID: "scope_assignments", Label: "Class assignments", Icon: "user-check", Order: 60, Permission: "iam.scope_assignments.view", Module: "iam"},
	{ID: "users", Label: "Users", Icon: "user-cog", Order: 61, Permission: "iam.users.view", Module: "iam"},
	{ID: "roles", Label: "Roles", Icon: "shield", Order: 62, Permission: "iam.roles.view", Module: "iam"},
	{ID: "parent_links", Label: "Parent accounts", Icon: "users-round", Order: 63, Permission: "iam.parent_links.view", Module: "iam"},
	{ID: "appearance", Label: "Appearance", Icon: "palette", Order: 64, Permission: "iam.appearance.view", Module: "iam"},
	// Transport masters: school-wide grants only, because a driver's or caretaker's route scope is not applied yet.
	{ID: "transport_stops", Label: "Transport stops", Icon: "map-pin", Order: 66, Permission: "trn.transport_stops.view", Module: "trn", TenantWide: true},
	{ID: "transport_routes", Label: "Transport routes", Icon: "route", Order: 67, Permission: "trn.transport_routes.view", Module: "trn", TenantWide: true},
	{ID: "transport_vehicles", Label: "Transport vehicles", Icon: "bus", Order: 68, Permission: "trn.transport_vehicles.view", Module: "trn", TenantWide: true},
	{ID: "transport_route_stop_mappings", Label: "Route stops", Icon: "list-ordered", Order: 69, Permission: "trn.transport_route_stop_mappings.view", Module: "trn", TenantWide: true},
	{ID: "transport_route_vehicle_mappings", Label: "Route vehicles", Icon: "bus-front", Order: 69, Permission: "trn.transport_route_vehicle_mappings.view", Module: "trn", TenantWide: true},
	// Circulars (COM-06): a teacher is offered it for their class sections; parents and students read circulars in their inbox.
	{ID: "circulars", Label: "Circulars", Icon: "megaphone", Order: 72, Permission: "com.circulars.view", Module: "com", TenantWide: true, NarrowScope: "class_section"},
	{ID: "instant_messages", Label: "Instant messages", Icon: "message-square", Order: 73, Permission: "com.instant_messages.view", Module: "com", TenantWide: true, NarrowScope: "class_section"},
	// Approvals: anyone may open it; the inbox shows only what the user may decide, and their own requests.
	{ID: "approvals", Label: "Approvals", Icon: "clipboard-check", Order: 70, Module: "wfl"},
	{ID: "profile", Label: "Profile", Icon: "user", Order: 90, MobileTab: true},
}

// MaxMobileTabs is the most tabs a bottom bar can hold.
const MaxMobileTabs = 5

// Visible returns the screens this user may open: permission held and module enabled.
func Visible(e Effective, enabled map[string]bool) []Screen {
	var out []Screen
	for _, s := range Screens {
		if s.Module != "" && !enabled[s.Module] {
			continue
		}
		if s.Permission != "" && !e.Can(s.Permission) {
			continue
		}
		if s.TenantWide && !hasTenantScope(e, s.Permission) && !onlyScope(e, s.Permission, s.NarrowScope) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// MobileTabs returns the ids of the visible screens that are tab candidates, at most MaxMobileTabs.
func MobileTabs(visible []Screen) []string {
	tabs := []string{}
	for _, s := range visible {
		if s.MobileTab && len(tabs) < MaxMobileTabs {
			tabs = append(tabs, s.ID)
		}
	}
	return tabs
}

func hasTenantScope(e Effective, permission string) bool {
	for _, sc := range e.Scopes[resourceOf(permission)] {
		if sc == ScopeTenant {
			return true
		}
	}
	return false
}

func onlyScope(e Effective, permission, kind string) bool {
	if kind == "" {
		return false
	}
	list := e.Scopes[resourceOf(permission)]
	for _, sc := range list {
		if !strings.HasPrefix(sc, kind+":") {
			return false
		}
	}
	return len(list) > 0
}
