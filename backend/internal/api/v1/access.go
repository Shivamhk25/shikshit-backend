package apiv1

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/problem"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
)

// AccessResolver builds a user's effective access (authz.Service satisfies it).
type AccessResolver interface {
	Resolve(ctx context.Context, userID string) (authz.Access, error)
}

// versionedResolver is implemented by resolvers that can reuse a result for the same access version (authz.Cache).
type versionedResolver interface {
	ResolveAt(ctx context.Context, userID string, version int64) (authz.Access, error)
}

// supportResolver is implemented by resolvers that can build a support visit's read-only access (authz.Service).
type supportResolver interface {
	ResolveSupport(ctx context.Context, visitorID, visitorName string) (authz.Access, error)
}

// supportMayCall lists what a read-only support visit may call.
func supportMayCall(operationID string) bool {
	if operationID == "GetMyAccess" || operationID == "EndSupportVisit" {
		return true
	}
	need, ok := operationAccess[operationID]
	return ok && strings.HasSuffix(need.Permission, ".view") && !documentOperations[operationID]
}

func (h *Handler) resolveFor(ctx context.Context, p identity.Principal) (authz.Access, error) {
	if p.Support != nil {
		r, ok := h.access.(supportResolver)
		if !ok {
			return authz.Access{}, errAuthNotConfigured
		}
		return r.ResolveSupport(ctx, p.UserID, p.Support.PlatformUserName)
	}
	if v, ok := h.access.(versionedResolver); ok {
		return v.ResolveAt(ctx, p.UserID, p.AccessVersion)
	}
	return h.access.Resolve(ctx, p.UserID)
}

// publicOperations are the operations that need no bearer token. A contract test keeps this set equal to the
// operations marked x-public in the OpenAPI spec, so a new operation is protected unless the contract says otherwise.
var publicOperations = map[string]bool{
	"GetHealthz":      true,
	"Login":           true,
	"RefreshToken":    true,
	"Logout":          true,
	"VerifyMfa":       true,
	"StartMfaSetup":   true,
	"ConfirmMfaSetup": true,
	"AcceptInvite":    true,
	// platform sign-in (decision 0017)
	"PlatformLogin":           true,
	"PlatformVerifyMfa":       true,
	"PlatformStartMfaSetup":   true,
	"PlatformConfirmMfaSetup": true,
	"PlatformRefresh":         true,
	"PlatformLogout":          true,
	// read-only support visits (decision 0018): the code is redeemed on the school's address
	"RedeemSupportVisit": true,
}

// PublicOperations returns a copy of the set of operations served without a bearer token (Go operation names).
func PublicOperations() map[string]bool {
	out := make(map[string]bool, len(publicOperations))
	for k, v := range publicOperations {
		out[k] = v
	}
	return out
}

// operationAccess is the permission and module each protected operation needs. A contract test keeps it equal to the
// x-permission / x-module declared in the OpenAPI spec, so the declaration and the enforcement cannot drift apart.
// Operations marked x-authenticated (any signed-in user) are in selfOperations instead.
var operationAccess = map[string]struct{ Permission, Module string }{
	"ListRooms":                 {"aca.rooms.view", "aca"},
	"GetControlTower":           {"onb.control_tower.view", "onb"},
	"AssignControlTowerDomain":  {"onb.control_tower.edit", "onb"},
	"MoveControlTowerDomain":    {"onb.control_tower.edit", "onb"},
	"GetGoLive":                 {"onb.golive.view", "onb"},
	"SignOffGoLive":             {"onb.golive.signoff", "onb"},
	"RevokeGoLive":              {"onb.golive.signoff", "onb"},
	"ListImportEntities":        {"onb.imports.view", "onb"},
	"GetImportPack":             {"onb.imports.view", "onb"},
	"GetImportSettings":         {"onb.maker_checker.view", "onb"},
	"UpdateImportSettings":      {"onb.maker_checker.manage", "onb"},
	"DownloadImportTemplate":    {"onb.imports.import", "onb"},
	"ListImportBatches":         {"onb.imports.view", "onb"},
	"UploadImport":              {"onb.imports.import", "onb"},
	"GetImportBatch":            {"onb.imports.view", "onb"},
	"ListImportRows":            {"onb.imports.view", "onb"},
	"DownloadImportErrors":      {"onb.imports.view", "onb"},
	"CommitImportBatch":         {"onb.imports.commit", "onb"},
	"RollbackImportBatch":       {"onb.imports.rollback", "onb"},
	"ApproveImportBatch":        {"onb.imports.review", "onb"},
	"RejectImportBatch":         {"onb.imports.review", "onb"},
	"GetRoom":                   {"aca.rooms.view", "aca"},
	"CreateRoom":                {"aca.rooms.create", "aca"},
	"UpdateRoom":                {"aca.rooms.edit", "aca"},
	"DeleteRoom":                {"aca.rooms.delete", "aca"},
	"ListAcademicYears":         {"aca.academic_years.view", "aca"},
	"GetAcademicYear":           {"aca.academic_years.view", "aca"},
	"CreateAcademicYear":        {"aca.academic_years.create", "aca"},
	"UpdateAcademicYear":        {"aca.academic_years.edit", "aca"},
	"DeleteAcademicYear":        {"aca.academic_years.delete", "aca"},
	"ListAcademicTerms":         {"aca.academic_terms.view", "aca"},
	"GetAcademicTerm":           {"aca.academic_terms.view", "aca"},
	"CreateAcademicTerm":        {"aca.academic_terms.create", "aca"},
	"UpdateAcademicTerm":        {"aca.academic_terms.edit", "aca"},
	"DeleteAcademicTerm":        {"aca.academic_terms.delete", "aca"},
	"GetYearRolloverChecklist":  {"ten.year_rollover.view", "ten"},
	"ListYearRolloverRuns":      {"ten.year_rollover.view", "ten"},
	"CreateRolloverYear":        {"ten.year_rollover.create", "ten"},
	"PreviewRolloverStep":       {"ten.year_rollover.create", "ten"},
	"RunRolloverStep":           {"ten.year_rollover.create", "ten"},
	"ListSchoolClasses":         {"aca.classes.view", "aca"},
	"GetSchoolClass":            {"aca.classes.view", "aca"},
	"CreateSchoolClass":         {"aca.classes.create", "aca"},
	"UpdateSchoolClass":         {"aca.classes.edit", "aca"},
	"DeleteSchoolClass":         {"aca.classes.delete", "aca"},
	"ListSections":              {"aca.sections.view", "aca"},
	"GetSection":                {"aca.sections.view", "aca"},
	"CreateSection":             {"aca.sections.create", "aca"},
	"UpdateSection":             {"aca.sections.edit", "aca"},
	"DeleteSection":             {"aca.sections.delete", "aca"},
	"ListSubjects":              {"aca.subjects.view", "aca"},
	"GetSubject":                {"aca.subjects.view", "aca"},
	"CreateSubject":             {"aca.subjects.create", "aca"},
	"UpdateSubject":             {"aca.subjects.edit", "aca"},
	"DeleteSubject":             {"aca.subjects.delete", "aca"},
	"ListSchoolDivisions":       {"aca.school_divisions.view", "aca"},
	"GetSchoolDivision":         {"aca.school_divisions.view", "aca"},
	"CreateSchoolDivision":      {"aca.school_divisions.create", "aca"},
	"UpdateSchoolDivision":      {"aca.school_divisions.edit", "aca"},
	"DeleteSchoolDivision":      {"aca.school_divisions.delete", "aca"},
	"ListAttendanceRegisters":   {"att.attendance_registers.view", "att"},
	"GetAttendanceRegister":     {"att.attendance_registers.view", "att"},
	"CreateAttendanceRegister":  {"att.attendance_registers.create", "att"},
	"UpdateAttendanceRegister":  {"att.attendance_registers.edit", "att"},
	"DeleteAttendanceRegister":  {"att.attendance_registers.delete", "att"},
	"ListAttendanceStatuses":    {"att.attendance_statuses.view", "att"},
	"GetAttendanceStatus":       {"att.attendance_statuses.view", "att"},
	"CreateAttendanceStatus":    {"att.attendance_statuses.create", "att"},
	"UpdateAttendanceStatus":    {"att.attendance_statuses.edit", "att"},
	"DeleteAttendanceStatus":    {"att.attendance_statuses.delete", "att"},
	"ListExaminationTypes":      {"exm.examination_types.view", "exm"},
	"GetExaminationType":        {"exm.examination_types.view", "exm"},
	"CreateExaminationType":     {"exm.examination_types.create", "exm"},
	"UpdateExaminationType":     {"exm.examination_types.edit", "exm"},
	"DeleteExaminationType":     {"exm.examination_types.delete", "exm"},
	"ListGradeScales":           {"exm.grade_scales.view", "exm"},
	"GetGradeScale":             {"exm.grade_scales.view", "exm"},
	"CreateGradeScale":          {"exm.grade_scales.create", "exm"},
	"UpdateGradeScale":          {"exm.grade_scales.edit", "exm"},
	"DeleteGradeScale":          {"exm.grade_scales.delete", "exm"},
	"ListGradeScaleBands":       {"exm.grade_scales.view", "exm"},
	"GetGradeScaleBand":         {"exm.grade_scales.view", "exm"},
	"CreateGradeScaleBand":      {"exm.grade_scales.create", "exm"},
	"UpdateGradeScaleBand":      {"exm.grade_scales.edit", "exm"},
	"DeleteGradeScaleBand":      {"exm.grade_scales.delete", "exm"},
	"ListExaminations":          {"exm.examinations.view", "exm"},
	"GetExamination":            {"exm.examinations.view", "exm"},
	"CreateExamination":         {"exm.examinations.create", "exm"},
	"UpdateExamination":         {"exm.examinations.edit", "exm"},
	"DeleteExamination":         {"exm.examinations.delete", "exm"},
	"ListEntranceExams":         {"exm.entrance_exams.view", "exm"},
	"GetEntranceExam":           {"exm.entrance_exams.view", "exm"},
	"CreateEntranceExam":        {"exm.entrance_exams.create", "exm"},
	"UpdateEntranceExam":        {"exm.entrance_exams.edit", "exm"},
	"DeleteEntranceExam":        {"exm.entrance_exams.delete", "exm"},
	"ListEntranceExamMappings":  {"exm.entrance_exam_mapping.view", "exm"},
	"GetEntranceExamMapping":    {"exm.entrance_exam_mapping.view", "exm"},
	"CreateEntranceExamMapping": {"exm.entrance_exam_mapping.create", "exm"},
	"UpdateEntranceExamMapping": {"exm.entrance_exam_mapping.edit", "exm"},
	"DeleteEntranceExamMapping": {"exm.entrance_exam_mapping.delete", "exm"},
	"ListEntityConfigs":         {"ten.entity_configs.view", "ten"},
	"GetEntityConfig":           {"ten.entity_configs.view", "ten"},
	"CreateEntityConfig":        {"ten.entity_configs.create", "ten"},
	"UpdateEntityConfig":        {"ten.entity_configs.edit", "ten"},
	"DeleteEntityConfig":        {"ten.entity_configs.delete", "ten"},
	"ListCampuses":              {"aca.campuses.view", "aca"},
	"GetCampus":                 {"aca.campuses.view", "aca"},
	"CreateCampus":              {"aca.campuses.create", "aca"},
	"UpdateCampus":              {"aca.campuses.edit", "aca"},
	"DeleteCampus":              {"aca.campuses.delete", "aca"},
	"ListHolidays":              {"aca.holiday_calendars.view", "aca"},
	"GetHoliday":                {"aca.holiday_calendars.view", "aca"},
	"CreateHoliday":             {"aca.holiday_calendars.create", "aca"},
	"UpdateHoliday":             {"aca.holiday_calendars.edit", "aca"},
	"DeleteHoliday":             {"aca.holiday_calendars.delete", "aca"},
	"ListCalendarEvents":        {"aca.academic_calendars.view", "aca"},
	"GetCalendarEvent":          {"aca.academic_calendars.view", "aca"},
	"CreateCalendarEvent":       {"aca.academic_calendars.create", "aca"},
	"UpdateCalendarEvent":       {"aca.academic_calendars.edit", "aca"},
	"DeleteCalendarEvent":       {"aca.academic_calendars.delete", "aca"},
	"ListElectiveGroups":        {"aca.elective_groups.view", "aca"},
	"ListFeeCategories":         {"fee.fee_category.view", "fee"},
	"CreateFeeCategory":         {"fee.fee_category.manage", "fee"},
	"GetFeeCategory":            {"fee.fee_category.view", "fee"},
	"UpdateFeeCategory":         {"fee.fee_category.manage", "fee"},
	"DeleteFeeCategory":         {"fee.fee_category.manage", "fee"},
	"ListFeeTypes":              {"fee.fee_types.view", "fee"},
	"CreateFeeType":             {"fee.fee_types.manage", "fee"},
	"GetFeeType":                {"fee.fee_types.view", "fee"},
	"UpdateFeeType":             {"fee.fee_types.manage", "fee"},
	"DeleteFeeType":             {"fee.fee_types.manage", "fee"},
	"ListConcessionTypes":       {"fee.concession_types.view", "fee"},
	"CreateConcessionType":      {"fee.concession_types.manage", "fee"},
	"GetConcessionType":         {"fee.concession_types.view", "fee"},
	"UpdateConcessionType":      {"fee.concession_types.manage", "fee"},
	"DeleteConcessionType":      {"fee.concession_types.manage", "fee"},
	"ListFeeSchedules":          {"fee.fee_schedules.view", "fee"},
	"CreateFeeSchedule":         {"fee.fee_schedules.manage", "fee"},
	"GetFeeSchedule":            {"fee.fee_schedules.view", "fee"},
	"UpdateFeeSchedule":         {"fee.fee_schedules.manage", "fee"},
	"DeleteFeeSchedule":         {"fee.fee_schedules.manage", "fee"},
	"ListLateFeeRules":          {"fee.late_fee_rules.view", "fee"},
	"CreateLateFeeRule":         {"fee.late_fee_rules.manage", "fee"},
	"GetLateFeeRule":            {"fee.late_fee_rules.view", "fee"},
	"UpdateLateFeeRule":         {"fee.late_fee_rules.manage", "fee"},
	"DeleteLateFeeRule":         {"fee.late_fee_rules.manage", "fee"},
	"ListPayments":              {"fee.payments.view", "fee"},
	"CreatePayment":             {"fee.payments.manage", "fee"},
	"GetPayment":                {"fee.payments.view", "fee"},
	"UpdatePayment":             {"fee.payments.manage", "fee"},
	"DeletePayment":             {"fee.payments.manage", "fee"},
	"ListPaymentRefunds":        {"fee.payment_refunds.view", "fee"},
	"CreatePaymentRefund":       {"fee.payment_refunds.manage", "fee"},
	"GetPaymentRefund":          {"fee.payment_refunds.view", "fee"},
	"UpdatePaymentRefund":       {"fee.payment_refunds.manage", "fee"},
	"DeletePaymentRefund":       {"fee.payment_refunds.manage", "fee"},
	"ListStudentFeeCollectionRegisters": {"fee.student_fee_collection_register.view", "fee"},
	"CreateStudentFeeCollectionRegister": {"fee.student_fee_collection_register.manage", "fee"},
	"GetStudentFeeCollectionRegister": {"fee.student_fee_collection_register.view", "fee"},
	"UpdateStudentFeeCollectionRegister": {"fee.student_fee_collection_register.manage", "fee"},
	"DeleteStudentFeeCollectionRegister": {"fee.student_fee_collection_register.manage", "fee"},
	"ListStudentConcessions":            {"fee.student_concessions.view", "fee"},
	"CreateStudentConcession":           {"fee.student_concessions.manage", "fee"},
	"GetStudentConcession":              {"fee.student_concessions.view", "fee"},
	"UpdateStudentConcession":           {"fee.student_concessions.manage", "fee"},
	"DeleteStudentConcession":           {"fee.student_concessions.manage", "fee"},
	"ListStudentFeeElections":           {"fee.student_fee_elections.view", "fee"},
	"CreateStudentFeeElection":          {"fee.student_fee_elections.manage", "fee"},
	"GetStudentFeeElection":             {"fee.student_fee_elections.view", "fee"},
	"UpdateStudentFeeElection":          {"fee.student_fee_elections.manage", "fee"},
	"DeleteStudentFeeElection":          {"fee.student_fee_elections.manage", "fee"},
	"ListFeeCollections":                {"fee.fee_collection.view", "fee"},
	"CreateFeeCollection":               {"fee.fee_collection.manage", "fee"},
	"GetFeeCollection":                  {"fee.fee_collection.view", "fee"},
	"ListStudentAbsences":               {"att.student_absences.view", "att"},
	"CreateStudentAbsence":              {"att.student_absences.manage", "att"},
	"GetStudentAbsence":                 {"att.student_absences.view", "att"},
	"UpdateStudentAbsence":              {"att.student_absences.manage", "att"},
	"DeleteStudentAbsence":              {"att.student_absences.manage", "att"},
	"ListAttendanceStatuses":            {"att.attendance_statuses.view", "att"},
	"CreateAttendanceStatus":            {"att.attendance_statuses.manage", "att"},
	"GetAttendanceStatus":               {"att.attendance_statuses.view", "att"},
	"UpdateAttendanceStatus":            {"att.attendance_statuses.manage", "att"},
	"DeleteAttendanceStatus":            {"att.attendance_statuses.manage", "att"},
	"ListAttendanceRegisters":           {"att.attendance_registers.view", "att"},
	"CreateAttendanceRegister":          {"att.attendance_registers.manage", "att"},
	"GetAttendanceRegister":             {"att.attendance_registers.view", "att"},
	"UpdateAttendanceRegister":          {"att.attendance_registers.manage", "att"},
	"DeleteAttendanceRegister":          {"att.attendance_registers.manage", "att"},
	"ListSmartCards":                    {"att.smart_cards.view", "att"},
	"CreateSmartCard":                   {"att.smart_cards.manage", "att"},
	"GetSmartCard":                      {"att.smart_cards.view", "att"},
	"UpdateSmartCard":                   {"att.smart_cards.manage", "att"},
	"DeleteSmartCard":                   {"att.smart_cards.manage", "att"},
	"ListCaptureContext":                {"att.capture_attendance.view", "att"},
	"ListCaptureRoster":                 {"att.capture_attendance.view", "att"},
	"CaptureAttendance":                 {"att.capture_attendance.manage", "att"},
	"GetElectiveGroup":          {"aca.elective_groups.view", "aca"},
	"CreateElectiveGroup":       {"aca.elective_groups.create", "aca"},
	"UpdateElectiveGroup":       {"aca.elective_groups.edit", "aca"},
	"DeleteElectiveGroup":       {"aca.elective_groups.delete", "aca"},
	"ListClassSectionMappings":  {"aca.class_section_mappings.view", "aca"},
	"GetClassSectionMapping":    {"aca.class_section_mappings.view", "aca"},
	"CreateClassSectionMapping": {"aca.class_section_mappings.create", "aca"},
	"UpdateClassSectionMapping": {"aca.class_section_mappings.edit", "aca"},
	"DeleteClassSectionMapping": {"aca.class_section_mappings.delete", "aca"},
	"ListSubjectClassMappings":  {"aca.subject_class_mappings.view", "aca"},
	"GetSubjectClassMapping":    {"aca.subject_class_mappings.view", "aca"},
	"CreateSubjectClassMapping": {"aca.subject_class_mappings.create", "aca"},
	"UpdateSubjectClassMapping": {"aca.subject_class_mappings.edit", "aca"},
	"DeleteSubjectClassMapping": {"aca.subject_class_mappings.delete", "aca"},
	"ListTextbooks":             {"aca.textbooks.view", "aca"},
	"GetTextbook":               {"aca.textbooks.view", "aca"},
	"CreateTextbook":            {"aca.textbooks.create", "aca"},
	"UpdateTextbook":            {"aca.textbooks.edit", "aca"},
	"DeleteTextbook":            {"aca.textbooks.delete", "aca"},
	"ListTextbookChapters":      {"aca.textbook_chapters.view", "aca"},
	"GetTextbookChapter":        {"aca.textbook_chapters.view", "aca"},
	"CreateTextbookChapter":     {"aca.textbook_chapters.create", "aca"},
	"UpdateTextbookChapter":     {"aca.textbook_chapters.edit", "aca"},
	"DeleteTextbookChapter":     {"aca.textbook_chapters.delete", "aca"},
	"ListDutyTypes":             {"aca.duty_types.view", "aca"},
	"GetDutyType":               {"aca.duty_types.view", "aca"},
	"CreateDutyType":            {"aca.duty_types.create", "aca"},
	"UpdateDutyType":            {"aca.duty_types.edit", "aca"},
	"DeleteDutyType":            {"aca.duty_types.delete", "aca"},
	"ListDutyRosters":           {"aca.duty_rosters.view", "aca"},
	"GetDutyRoster":             {"aca.duty_rosters.view", "aca"},
	"CreateDutyRoster":          {"aca.duty_rosters.create", "aca"},
	"UpdateDutyRoster":          {"aca.duty_rosters.edit", "aca"},
	"DeleteDutyRoster":          {"aca.duty_rosters.delete", "aca"},
	"ListDutyAssignments":       {"aca.duty_assignments.view", "aca"},
	"GetDutyAssignment":         {"aca.duty_assignments.view", "aca"},
	"CreateDutyAssignment":      {"aca.duty_assignments.create", "aca"},
	"UpdateDutyAssignment":      {"aca.duty_assignments.edit", "aca"},
	"DeleteDutyAssignment":      {"aca.duty_assignments.delete", "aca"},
	// the daily diary (ACA-07): a teacher's class-section grant narrows reads and writes to their sections (scopedResources)
	"ListDailyDiaryEntries":    {"aca.daily_diary.view", "aca"},
	"GetDailyDiaryEntry":       {"aca.daily_diary.view", "aca"},
	"CreateDailyDiaryEntry":    {"aca.daily_diary.create", "aca"},
	"UpdateDailyDiaryEntry":    {"aca.daily_diary.edit", "aca"},
	"DeleteDailyDiaryEntry":    {"aca.daily_diary.delete", "aca"},
	"ListStudents":             {"stu.students.view", "stu"},
	"GetStudent":               {"stu.students.view", "stu"},
	"CreateStudent":            {"stu.students.create", "stu"},
	"UpdateStudent":            {"stu.students.edit", "stu"},
	"DeleteStudent":            {"stu.students.delete", "stu"},
	"ListFeeCategories":        {"fee.fee_category.view", "fee"},
	"GetFeeCategory":           {"fee.fee_category.view", "fee"},
	"CreateFeeCategory":        {"fee.fee_category.create", "fee"},
	"UpdateFeeCategory":        {"fee.fee_category.edit", "fee"},
	"DeleteFeeCategory":        {"fee.fee_category.delete", "fee"},
	"ListFeeTypes":             {"fee.fee_types.view", "fee"},
	"GetFeeType":               {"fee.fee_types.view", "fee"},
	"CreateFeeType":            {"fee.fee_types.create", "fee"},
	"UpdateFeeType":            {"fee.fee_types.edit", "fee"},
	"DeleteFeeType":            {"fee.fee_types.delete", "fee"},
	"ListConcessionTypes":      {"fee.concession_types.view", "fee"},
	"GetConcessionType":        {"fee.concession_types.view", "fee"},
	"CreateConcessionType":     {"fee.concession_types.create", "fee"},
	"UpdateConcessionType":     {"fee.concession_types.edit", "fee"},
	"DeleteConcessionType":     {"fee.concession_types.delete", "fee"},
	"ListStudentFeeElections":  {"fee.student_fee_elections.view", "fee"},
	"GetStudentFeeElection":    {"fee.student_fee_elections.view", "fee"},
	"CreateStudentFeeElection": {"fee.student_fee_elections.create", "fee"},
	"UpdateStudentFeeElection": {"fee.student_fee_elections.edit", "fee"},
	"DeleteStudentFeeElection": {"fee.student_fee_elections.delete", "fee"},
	"ListTransportFees":        {"fee.transport_fees.view", "fee"},
	"GetTransportFee":          {"fee.transport_fees.view", "fee"},
	"CreateTransportFee":       {"fee.transport_fees.create", "fee"},
	"UpdateTransportFee":       {"fee.transport_fees.edit", "fee"},
	"DeleteTransportFee":       {"fee.transport_fees.delete", "fee"},
	"ListTransportStops":       {"trn.transport_stops.view", "trn"},
	"GetTransportStop":         {"trn.transport_stops.view", "trn"},
	"CreateTransportStop":      {"trn.transport_stops.create", "trn"},
	"UpdateTransportStop":      {"trn.transport_stops.edit", "trn"},
	"DeleteTransportStop":      {"trn.transport_stops.delete", "trn"},
	"ListTransportRoutes":      {"trn.transport_routes.view", "trn"},
	"GetTransportRoute":        {"trn.transport_routes.view", "trn"},
	"CreateTransportRoute":     {"trn.transport_routes.create", "trn"},
	"UpdateTransportRoute":     {"trn.transport_routes.edit", "trn"},
	"DeleteTransportRoute":     {"trn.transport_routes.delete", "trn"},
	"ListTransportVehicles":    {"trn.transport_vehicles.view", "trn"},
	"GetTransportVehicle":      {"trn.transport_vehicles.view", "trn"},
	"CreateTransportVehicle":   {"trn.transport_vehicles.create", "trn"},
	"UpdateTransportVehicle":   {"trn.transport_vehicles.edit", "trn"},
	"DeleteTransportVehicle":   {"trn.transport_vehicles.delete", "trn"},
	// transport route mappings (TRN-19, TRN-16)
	"ListTransportRouteStopMappings":     {"trn.transport_route_stop_mappings.view", "trn"},
	"GetTransportRouteStopMapping":       {"trn.transport_route_stop_mappings.view", "trn"},
	"CreateTransportRouteStopMapping":    {"trn.transport_route_stop_mappings.create", "trn"},
	"UpdateTransportRouteStopMapping":    {"trn.transport_route_stop_mappings.edit", "trn"},
	"DeleteTransportRouteStopMapping":    {"trn.transport_route_stop_mappings.delete", "trn"},
	"ListTransportRouteVehicleMappings":  {"trn.transport_route_vehicle_mappings.view", "trn"},
	"GetTransportRouteVehicleMapping":    {"trn.transport_route_vehicle_mappings.view", "trn"},
	"CreateTransportRouteVehicleMapping": {"trn.transport_route_vehicle_mappings.create", "trn"},
	"UpdateTransportRouteVehicleMapping": {"trn.transport_route_vehicle_mappings.edit", "trn"},
	"DeleteTransportRouteVehicleMapping": {"trn.transport_route_vehicle_mappings.delete", "trn"},
	"ListPayments":                       {"fee.payments.view", "fee"},
	"GetPayment":                         {"fee.payments.view", "fee"},
	"ListStudentAbsences":                {"att.student_absences.view", "att"},
	"GetStudentAbsence":                  {"att.student_absences.view", "att"},
	"CreateStudentAbsence":               {"att.student_absences.create", "att"},
	"UpdateStudentAbsence":               {"att.student_absences.edit", "att"},
	"DeleteStudentAbsence":               {"att.student_absences.delete", "att"},
	"ListStudentEnrollments":             {"stu.students.view", "stu"},
	"GetStudentEnrollment":               {"stu.students.view", "stu"},
	"CreateStudentEnrollment":            {"stu.students.create", "stu"},
	"UpdateStudentEnrollment":            {"stu.students.edit", "stu"},
	"DeleteStudentEnrollment":            {"stu.students.delete", "stu"},
	"ListGuardians":                      {"stu.students.view", "stu"},
	"GetGuardian":                        {"stu.students.view", "stu"},
	"CreateGuardian":                     {"stu.students.create", "stu"},
	"UpdateGuardian":                     {"stu.students.edit", "stu"},
	"DeleteGuardian":                     {"stu.students.delete", "stu"},
	"ListStudentGuardians":               {"stu.students.view", "stu"},
	"GetStudentGuardian":                 {"stu.students.view", "stu"},
	"CreateStudentGuardian":              {"stu.students.create", "stu"},
	"UpdateStudentGuardian":              {"stu.students.edit", "stu"},
	"DeleteStudentGuardian":              {"stu.students.delete", "stu"},
	"ListStudentAddresses":               {"stu.student_addresses.view", "stu"},
	"GetStudentAddress":                  {"stu.student_addresses.view", "stu"},
	"CreateStudentAddress":               {"stu.student_addresses.create", "stu"},
	"UpdateStudentAddress":               {"stu.student_addresses.edit", "stu"},
	"DeleteStudentAddress":               {"stu.student_addresses.delete", "stu"},
	"ListStudentConductRecords":          {"stu.student_conduct.view", "stu"},
	"GetStudentConductRecord":            {"stu.student_conduct.view", "stu"},
	"CreateStudentConductRecord":         {"stu.student_conduct.create", "stu"},
	"UpdateStudentConductRecord":         {"stu.student_conduct.edit", "stu"},
	"DeleteStudentConductRecord":         {"stu.student_conduct.delete", "stu"},
	"ListEnquiries":                      {"adm.enquiry.view", "adm"},
	"GetEnquiry":                         {"adm.enquiry.view", "adm"},
	"CreateEnquiry":                      {"adm.enquiry.create", "adm"},
	"UpdateEnquiry":                      {"adm.enquiry.edit", "adm"},
	"DeleteEnquiry":                      {"adm.enquiry.delete", "adm"},
	"ListEnquiryDiscussions":             {"adm.enquiry_discussions.view", "adm"},
	"GetEnquiryDiscussion":               {"adm.enquiry_discussions.view", "adm"},
	"CreateEnquiryDiscussion":            {"adm.enquiry_discussions.create", "adm"},
	"UpdateEnquiryDiscussion":            {"adm.enquiry_discussions.edit", "adm"},
	"DeleteEnquiryDiscussion":            {"adm.enquiry_discussions.delete", "adm"},
	"ListStudentRegistrations":           {"adm.student_registrations.view", "adm"},
	"GetStudentRegistration":             {"adm.student_registrations.view", "adm"},
	"CreateStudentRegistration":          {"adm.student_registrations.create", "adm"},
	"UpdateStudentRegistration":          {"adm.student_registrations.edit", "adm"},
	"DeleteStudentRegistration":          {"adm.student_registrations.delete", "adm"},
	"RegisterEnquiry":                    {"adm.student_registrations.create", "adm"},
	"GetAdmissionInsights":               {"adm.admission_insights.view", "adm"},
	"ListPromotions":                     {"stu.student_promotions.view", "stu"},
	"GetPromotionProposal":               {"stu.student_promotions.view", "stu"},
	"GetPromotion":                       {"stu.student_promotions.view", "stu"},
	"CreatePromotion":                    {"stu.student_promotions.create", "stu"},
	"UpdatePromotion":                    {"stu.student_promotions.create", "stu"},
	"PreviewPromotion":                   {"stu.student_promotions.create", "stu"},
	"CommitPromotion":                    {"stu.student_promotions.edit", "stu"},
	"UndoPromotion":                      {"stu.student_promotions.edit", "stu"},
	"DiscardPromotion":                   {"stu.student_promotions.delete", "stu"},
	"ListAdmissions":                     {"adm.admissions.view", "adm"},
	"GetAdmission":                       {"adm.admissions.view", "adm"},
	"AdmitRegistration":                  {"adm.admissions.create", "adm"},
	"PreviewAdmissions":                  {"adm.admissions.create", "adm"},
	"AdmitRegistrations":                 {"adm.admissions.create", "adm"},
	"ListScopeAssignments":               {"iam.scope_assignments.view", "iam"},
	"CreateScopeAssignment":              {"iam.scope_assignments.edit", "iam"},
	"DeleteScopeAssignment":              {"iam.scope_assignments.edit", "iam"},
	"ListUsers":                          {"iam.users.view", "iam"},
	"CreateUser":                         {"iam.users.create", "iam"},
	"GetUser":                            {"iam.users.view", "iam"},
	"UpdateUser":                         {"iam.users.edit", "iam"},
	"DeactivateUser":                     {"iam.users.edit", "iam"},
	"LockUser":                           {"iam.users.edit", "iam"},
	"ReactivateUser":                     {"iam.users.edit", "iam"},
	"ResetUserPassword":                  {"iam.users.edit", "iam"},
	"UnlockUser":                         {"iam.users.edit", "iam"},
	"ListPermissionCatalog":              {"iam.roles.view", "iam"},
	"ListRoles":                          {"iam.roles.view", "iam"},
	"GetRole":                            {"iam.roles.view", "iam"},
	"CreateRole":                         {"iam.roles.create", "iam"},
	"CloneRole":                          {"iam.roles.create", "iam"},
	"UpdateRole":                         {"iam.roles.edit", "iam"},
	"DeleteRole":                         {"iam.roles.delete", "iam"},
	"ListUserRoles":                      {"iam.users.view", "iam"},
	"SetUserRoles":                       {"iam.users.edit", "iam"},
	"ResetUserMfa":                       {"iam.users.edit", "iam"},
	"ListParentLinks":                    {"iam.parent_links.view", "iam"},
	"LinkParentAccount":                  {"iam.parent_links.create", "iam"},
	"UnlinkParentAccount":                {"iam.parent_links.delete", "iam"},
	"SetParentChildAccess":               {"iam.parent_links.edit", "iam"},
	"GetInstituteAppearance":             {"iam.appearance.view", "iam"},
	"SetInstituteAppearance":             {"iam.appearance.manage", "iam"},
	// CRT-03 certificate templates and CRT-05 print templates: school data, institute-wide (not in scopedResources)
	"ListCertificateTemplates":    {"crt.certificate_templates.view", "crt"},
	"GetCertificateTemplate":      {"crt.certificate_templates.view", "crt"},
	"CreateCertificateTemplate":   {"crt.certificate_templates.create", "crt"},
	"UpdateCertificateTemplate":   {"crt.certificate_templates.edit", "crt"},
	"DeleteCertificateTemplate":   {"crt.certificate_templates.delete", "crt"},
	"ListCertificatePlaceholders": {"crt.certificate_templates.view", "crt"},
	"ListPrintTemplates":          {"crt.print_templates.view", "crt"},
	"GetPrintTemplate":            {"crt.print_templates.view", "crt"},
	"CreatePrintTemplate":         {"crt.print_templates.create", "crt"},
	"UpdatePrintTemplate":         {"crt.print_templates.edit", "crt"},
	"DeletePrintTemplate":         {"crt.print_templates.delete", "crt"},
	"ListPrintTemplateTokens":     {"crt.print_templates.view", "crt"},
	// CRT-04 report card templates: school data, institute-wide (not in scopedResources)
	"ListReportCardTemplates":        {"crt.report_card_templates.view", "crt"},
	"GetReportCardTemplate":          {"crt.report_card_templates.view", "crt"},
	"CreateReportCardTemplate":       {"crt.report_card_templates.create", "crt"},
	"UpdateReportCardTemplate":       {"crt.report_card_templates.edit", "crt"},
	"DeleteReportCardTemplate":       {"crt.report_card_templates.delete", "crt"},
	"CopyReportCardTemplate":         {"crt.report_card_templates.create", "crt"},
	"ListReportCardSignatureOptions": {"crt.report_card_templates.view", "crt"},
	// ASG-02 assignments and ASG-03 submissions
	"ListAssignments":            {"asg.assignments.view", "asg"},
	"GetAssignment":              {"asg.assignments.view", "asg"},
	"CreateAssignment":           {"asg.assignments.create", "asg"},
	"UpdateAssignment":           {"asg.assignments.edit", "asg"},
	"DeleteAssignment":           {"asg.assignments.delete", "asg"},
	"ListAssignmentSubmissions":  {"asg.assignment_submissions.view", "asg"},
	"GetAssignmentSubmission":    {"asg.assignment_submissions.view", "asg"},
	"CreateAssignmentSubmission": {"asg.assignment_submissions.create", "asg"},
	"UpdateAssignmentSubmission": {"asg.assignment_submissions.edit", "asg"},
	"DeleteAssignmentSubmission": {"asg.assignment_submissions.delete", "asg"},
	// parent and student self-service (founder A-35): the role decides whether the screen is on; which student is
	// decided by the service (stuscope.SelfOrChildOfAccount). The Student template grants slf.*.* with scope self,
	// kept the same way. The Parent template grants slf.*.* with scope own_children, which Compute
	// keeps as a permission with no scoped records; slf resources are not in scopedResources, so no narrowing applies.
	"GetMyChildProfile":            {"slf.child_switcher.view", "slf"},
	"GetMyChildPhoto":              {"slf.child_switcher.view", "slf"},
	"GetMyChildAttendanceCalendar": {"slf.attendance_calendar.view", "slf"},
	"GetMyToday":                   {"slf.today_view.view", "slf"}, // SLF-02; each card also needs its own permission
	// a staff member's own workspace (STF-01): every staff template grants stf.*.* with scope self; each card also
	// needs its own permission, checked by the handler
	"GetMyWorkspace": {"stf.my_workspace.view", "stf"},
	"GetMyDiary":     {"slf.timetable_and.view", "slf"},
	// SLF-05 homework: which student and assignment are decided by the homework service (SelfOrChildOfAccount and
	// the child's current class section); it also needs the Students and Assignments modules (404 when off).
	"ListMyAssignments":  {"slf.homework_and.view", "slf"},
	"GetMyAssignment":    {"slf.homework_and.view", "slf"},
	"SubmitMyAssignment": {"slf.homework_and.create", "slf"},
	// a parent's own fee screens (founder A-35): the Parent role decides whether they are on; which child is decided
	// by the fee services (ChildOfAccount). The module stays fee: with Fees off the screens do not exist (404).
	"ListMyFeeDues":         {"slf.fee_dues.view", "fee"},
	"ListMyFeeDeclarations": {"slf.fee_dues.view", "fee"},
	"ListMyFeePayments":     {"slf.fee_dues.view", "fee"},
	"DeclareFeePayment":     {"slf.fee_dues.create", "fee"},
	"StartFeePayment":       {"slf.fee_dues.create", "fee"},
	// SLF-07: the receipt of one of those payments, as a PDF or a short link (which receipt: AccountReceipt)
	"GetMyFeeReceiptPdf":  {"slf.fee_dues.view", "fee"},
	"GetMyFeeReceiptLink": {"slf.fee_dues.view", "fee"},
}

// scopedResources lists resources whose records are personal data of children. A caller whose scope for the resource
// covers the whole institute uses them freely. Anyone else may only read, and only through a narrower scope the
// resource's service knows how to apply; every other case is refused (403) rather than served unfiltered.
var scopedResources = map[string]*scopePolicy{
	// a teacher reads the students, enrollments and guardians of the class sections they are assigned to
	"stu.students": {classSections: true},
	// the identity card is the same student data (and their guardians) read through the same section limit (STU-01)
	"stu.student_identity": {classSections: true},
	// addresses are not offered to class-section scopes: a teacher has no need for a child's home address
	"stu.student_addresses": {},
	// conduct records are a child's disciplinary history: tenant-wide grants only (STU-06)
	"stu.student_conduct": {},
	// enquiries carry a child's and a parent's details and have no class-section link: only tenant-wide grants may use them
	"adm.enquiry": {},
	// discussions quote what a parent said about a child: tenant-wide grants only, like the enquiry they belong to
	"adm.enquiry_discussions": {},
	// registrations carry a child's and a parent's details and have no class-section link either: tenant-wide grants only
	"adm.student_registrations": {},
	// the insights summarise enquiries and registrations, so they follow the same rule: tenant-wide grants only
	"adm.admission_insights": {},
	// a child's certificates and a parent's ID proof: tenant-wide grants only (STU-03). A teacher's class-section grant
	// does not reach them, whatever its scope.
	"stu.student_documents": {},
	// why a child leaves (health, money) and the transfer certificate: tenant-wide grants only (STU-08)
	"stu.student_transfers": {},
	// why a child is away (health, money): tenant-wide grants only (STU-09)
	"stu.student_pauses": {},
	// former students and their transfer certificate numbers: tenant-wide grants only (STU-10)
	"stu.alumni": {},
	// electives are academic data, not sensitive personal data: a teacher records choices and files change requests for the
	// students of their class sections. Unlike students, writes are allowed under a class-section scope too; every write
	// in these services checks the student is in the caller's sections (electives.InScope, stuscope) and answers as if
	// the student did not exist otherwise.
	// capture attendance: a teacher marks the class sections they are assigned to; the service answers 404 for any other
	// attendance insights: figures over the same marks, narrowed to a teacher's class sections (read only)
	// absence reports can name an illness: a teacher reads, records, changes and deletes only those of students enrolled
	// in their class sections; the service checks the stored report and the student named (ATT-04, A-33)
	"att.attendance_insights":        {classSections: true},
	"att.capture_attendance":         {classSections: true, classSectionWrites: true},
	"att.student_absences":           {classSections: true, classSectionWrites: true},
	"stu.student_electives":          {classSections: true, classSectionWrites: true},
	"stu.student_elective_approvals": {classSections: true, classSectionWrites: true},
	// examinations are academic records of a class section: a teacher reads and sets the papers of the class sections
	// they are assigned to; the service narrows reads and answers 404 for any other examination (EXM-02)
	"exm.examinations": {classSections: true, classSectionWrites: true},
	// examinations are academic records of a class section: a teacher reads and sets the papers of the class sections
	// entrance exam candidates are applicants (a child's name, the class applied for) with no class section yet: tenant-wide
	// grants only, like the admission registrations they come from (EXM-09). A class-section grant is refused; the default
	// Teacher role holds a separate tenant-wide grant for this resource only (founder, A-35 a; migration 000083).
	"exm.entrance_exam_registrations": {},
	// the daily diary (ACA-07): a teacher reads and writes the diary of the class sections assigned to them; every write
	// checks the entry's and the new class section against the same sections (dailydiary) and answers as if it did not exist
	"aca.daily_diary": {classSections: true, classSectionWrites: true},
	// the admissions queue is the same registrations, and admitting creates students: tenant-wide grants only
	// a family's fees, concessions and receipts: school-wide grants only
	// duty assignments name a staff member: a teacher (class-section grant) reads only their own, never anyone else's
	// (founder, 2026-11-30); school-wide grants (Principal, Registrar, HR manager) read all
	"aca.duty_assignments":                {ownRecords: true},
	"fee.student_concessions":             {},
	"fee.fee_collection":                  {},
	"fee.student_fee_elections":           {},
	"fee.payments":                        {},
	"fee.payment_refunds":                 {},
	"fee.student_fee_collection_register": {},
	"fee.fee_insights":                    {classSections: true}, // totals, not records: a teacher sees their own sections
	"fee.registration_payments":           {},
	"fee.payment_declarations":            {},
	"fee.payment_gateway_status":          {},
	"adm.admissions":                      {},
	// transport masters are not personal data, but drivers and caretakers hold their trn grants for their assigned
	// route only. Until a driver is assigned to a route (TRN-11 with TRN-16) these services cannot apply that scope, so
	// only school-wide grants may use them: a driver must not read or edit the whole fleet (TRN-13 to TRN-16, TRN-19).
	"trn.transport_stops":                  {},
	"trn.transport_routes":                 {},
	"trn.transport_vehicles":               {},
	"trn.transport_route_stop_mappings":    {},
	"trn.transport_route_vehicle_mappings": {},
	// assignments and their submissions: a teacher works on the class sections they are assigned to, reads and writes
	// alike; both services narrow reads to those sections and answer as if anything else did not exist. Parents and
	// students hold no asg grant: their own child's homework comes through self-service (SLF-05).
	"asg.assignments":            {classSections: true, classSectionWrites: true},
	"asg.assignment_submissions": {classSections: true, classSectionWrites: true},
	// assignment insights: figures over the same assignments and submissions, narrowed to a teacher's sections (read only)
	"asg.assignment_insights": {classSections: true},
}

// scopePolicy says what a caller limited to class sections may do with a resource. classSections: read the records of those
// sections (the service narrows them). classSectionWrites: also create, change and delete, which the service must check
// against the same sections.
//
// ownRecords: a caller without a school-wide grant may only read the records that name them (their own duty
// assignments); every write is refused. It takes precedence over classSections.
type scopePolicy struct{ classSections, classSectionWrites, ownRecords bool }

// narrowToScope returns the context to serve the request with, or false to refuse it. scopes are the caller's scopes
// for the resource ("tenant", "class_section:<mapping id>", ...).
func narrowToScope(ctx context.Context, p *scopePolicy, scopes []string, permission string) (context.Context, bool) {
	if contains(scopes, authz.ScopeTenant) {
		return ctx, true
	}
	if p.ownRecords {
		who, ok := PrincipalFrom(ctx)
		if !ok || who.UserID == "" || !strings.HasSuffix(permission, ".view") {
			return ctx, false
		}
		return scope.WithOwnRecords(ctx, who.UserID), true
	}
	if !p.classSections || (!strings.HasSuffix(permission, ".view") && !p.classSectionWrites) {
		return ctx, false
	}
	ids := []string{}
	for _, sc := range scopes {
		ref, ok := strings.CutPrefix(sc, "class_section:")
		if !ok {
			return ctx, false // a scope this resource cannot apply (self, owned, a hostel): refuse rather than guess
		}
		ids = append(ids, ref)
	}
	// no assignment at all still narrows: the caller sees nothing
	return scope.WithClassSections(ctx, ids), true
}

// permissionResource is the "module.resource" part of a permission code: "stu.students.view" gives "stu.students".
func permissionResource(code string) string {
	if i := strings.LastIndexByte(code, '.'); i > 0 {
		return code[:i]
	}
	return code
}

// OperationAccess returns a copy of the permission table (for the contract test).
func OperationAccess() map[string][2]string {
	out := make(map[string][2]string, len(operationAccess))
	for k, v := range operationAccess {
		out[k] = [2]string{v.Permission, v.Module}
	}
	return out
}

type principalKey struct{}
type accessKey struct{}

// AccessFrom returns the caller's resolved access, available to handlers of operations that declare a permission.
func AccessFrom(ctx context.Context) (authz.Access, bool) {
	a, ok := ctx.Value(accessKey{}).(authz.Access)
	return a, ok
}

// PrincipalFrom returns the authenticated caller stored by the authentication middleware.
func PrincipalFrom(ctx context.Context) (identity.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(identity.Principal)
	return p, ok
}

// authenticate requires a valid bearer token on every operation that is not public, then stores the Principal on the
// request context and advertises the caller's access version so clients know when to refetch /me/access. An
// institute operation must be in operationAccess (permission checked) or selfOperations; anything else gets 403.
func (h *Handler) authenticate(next gen.StrictHandlerFunc, operationID string) gen.StrictHandlerFunc {
	if publicOperations[operationID] {
		return next
	}
	if platformOperations[operationID] {
		return func(c echo.Context, request any) (any, error) {
			ctx, ok, err := h.authenticatePlatform(c.Request().Context(), c.Request().Header.Get(echo.HeaderAuthorization))
			if err != nil {
				return nil, err
			}
			if !ok {
				c.Response().Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				return nil, problem.Write(c, http.StatusUnauthorized, "unauthenticated", "")
			}
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c, request)
		}
	}
	return func(c echo.Context, request any) (any, error) {
		token, ok := bearerToken(c.Request().Header.Get(echo.HeaderAuthorization))
		if !ok || h.auth == nil {
			return nil, problem.Write(c, http.StatusUnauthorized, "unauthenticated", "")
		}
		p, err := h.auth.Authenticate(c.Request().Context(), token)
		if err != nil {
			if errors.Is(err, identity.ErrUnauthenticated) {
				c.Response().Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				return nil, problem.Write(c, http.StatusUnauthorized, "unauthenticated", "")
			}
			return nil, err
		}
		c.Response().Header().Set("X-Access-Version", itoa(p.AccessVersion))
		// Fail closed: an operation with no access rule (not public, platform, permissioned or self) is a wiring bug.
		// It is refused for everyone instead of being served to any signed-in user.
		need, permissioned := operationAccess[operationID]
		if !permissioned && !selfOperations[operationID] {
			c.Logger().Errorf("access: operation %s has no access rule (public, platform, permission or self); refused", operationID)
			return nil, problem.Write(c, http.StatusForbidden, "permission_denied", "You do not have permission to do this.")
		}
		ctx := context.WithValue(c.Request().Context(), principalKey{}, p)
		// A support visit (SAD-05) may only read: its own access payload, ending the visit, and operations whose
		// permission is a ".view". Everything else is refused before any handler runs.
		if p.Support != nil && !supportMayCall(operationID) {
			return nil, problem.Write(c, http.StatusForbidden, "read_only_visit", "This is a read-only support visit. Nothing can be changed.")
		}

		if permissioned {
			if h.access == nil {
				return nil, errAuthNotConfigured
			}
			a, err := h.resolveFor(ctx, p)
			if err != nil {
				if errors.Is(err, authz.ErrUnknownUser) {
					return nil, problem.Write(c, http.StatusUnauthorized, "unauthenticated", "")
				}
				return nil, err
			}
			// A module the institute has not bought does not exist for it (404); a module it has, but a permission the
			// user lacks, is a clear 403.
			if !contains(a.Modules, need.Module) {
				return nil, problem.Write(c, http.StatusNotFound, "not_found", "")
			}
			if !a.Effective.Can(need.Permission) {
				return nil, problem.Write(c, http.StatusForbidden, "permission_denied", "You do not have permission to do this.")
			}
			if res := permissionResource(need.Permission); scopedResources[res] != nil {
				narrowed, ok := narrowToScope(ctx, scopedResources[res], a.Effective.Scopes[res], need.Permission)
				if !ok {
					return nil, problem.Write(c, http.StatusForbidden, "permission_denied", "You do not have permission to do this.")
				}
				ctx = narrowed
			}
			ctx = context.WithValue(ctx, accessKey{}, a)
			if p.Support != nil {
				// every read during a visit goes into the school's audit trail, with the reason
				r, ok := h.auth.(supportAuthenticator)
				if !ok {
					return nil, errAuthNotConfigured
				}
				if err := r.RecordSupportRead(ctx, p, operationID, c.Request().URL.Path); err != nil {
					return nil, err
				}
			}
		}
		c.SetRequest(c.Request().WithContext(ctx))
		return next(c, request)
	}
}

// bearerToken extracts the token from "Authorization: Bearer <token>" (the scheme is case-insensitive).
func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// GetMyAccess implements GET /me/access: everything web and mobile need to decide what to show.
func (h *Handler) GetMyAccess(ctx context.Context, _ gen.GetMyAccessRequestObject) (gen.GetMyAccessResponseObject, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok || h.access == nil {
		return nil, errAuthNotConfigured
	}
	if p.Support != nil {
		a, err := h.resolveFor(ctx, p)
		if err != nil {
			return nil, err
		}
		body := toAccessPayload(a)
		body.Visit = &gen.SupportVisitInfo{By: p.Support.PlatformUserName, Reason: p.Support.Reason, ExpiresAt: p.Support.ExpiresAt}
		return gen.GetMyAccess200JSONResponse{Body: body, Headers: gen.GetMyAccess200ResponseHeaders{XAccessVersion: 0}}, nil
	}
	a, err := h.access.Resolve(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	return gen.GetMyAccess200JSONResponse{Body: toAccessPayload(a), Headers: gen.GetMyAccess200ResponseHeaders{XAccessVersion: int(a.Version)}}, nil
}

func toAccessPayload(a authz.Access) gen.AccessPayload {
	var out gen.AccessPayload
	out.User = gen.AccessUser{Id: openapi_types.UUID(uuid.MustParse(a.UserID)), Name: a.UserName, Tier: gen.AccessUserTier("tenant")}
	if a.PersonType != nil {
		pt := gen.AccessUserPersonType(*a.PersonType)
		out.User.PersonType = &pt
		if *a.PersonType == "student" && a.PersonID != nil {
			if id, err := uuid.Parse(*a.PersonID); err == nil {
				sid := openapi_types.UUID(id)
				out.User.StudentId = &sid
			}
		}
	}
	t := gen.AccessTenant{Id: openapi_types.UUID(uuid.MustParse(a.Tenant.ID)), Name: a.Tenant.Name, Modules: nonNil(a.Modules)}
	if primary, ok := a.Tenant.Brand["primary"].(string); ok {
		t.Brand.Primary = primary
	}
	if preset, ok := a.Tenant.Brand["preset"].(string); ok && preset != "" {
		p := gen.AccessTenantBrandPreset(preset)
		t.Brand.Preset = &p
	}
	out.Tenant = &t
	out.Permissions = nonNil(a.Effective.Permissions)
	out.Scopes = a.Effective.Scopes
	out.FieldMasks = map[string][]string{} // field masks arrive with IAM-07
	out.Workspace.Home = a.Home
	out.Workspace.Navigation = make([]gen.NavItem, 0, len(a.Screens))
	for _, s := range a.Screens {
		icon := s.Icon
		item := gen.NavItem{ScreenId: s.ID, Label: s.Label, Order: s.Order}
		if icon != "" {
			item.Icon = &icon
		}
		out.Workspace.Navigation = append(out.Workspace.Navigation, item)
	}
	out.Mobile.Tabs = authz.MobileTabs(a.Screens)
	out.Mobile.Features = []string{}
	out.Approvals.CanApprove = []string{} // approval types arrive with the workflow engine
	out.Version = int(a.Version)
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
