// Package examinations implements EXM-02 Examinations: one paper of one subject for one class section on one day, of
// an examination type, in an academic term. The academic year is the term's year (the database keeps them in step).
// A caller limited to class sections (a teacher) reads and writes only the examinations of those class sections; any
// other examination is answered as if it did not exist. Founder answer A-30: passing marks may have two decimals (d); an
// examination may override its type's grade scale, and the read model shows the scale that applies (e); the teacher
// named on an examination must be assigned to its class section (f).
package examinations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/gradescales"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/marks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the examination does not exist in this institute (or is outside the caller's scope).
var ErrNotFound = resource.ErrNotFound

// MaxMarks is the highest maximum an examination may have.
const MaxMarks = marks.MaxMarks

// Examination is an examination as the API shows it. Times are "HH:MM", India time.
type Examination struct {
	ID                  string  `json:"id"`
	Title               string  `json:"title"`
	ExaminationTypeID   string  `json:"examinationTypeId"`
	ExaminationTypeCode string  `json:"examinationTypeCode"`
	ExaminationTypeName string  `json:"examinationTypeName"`
	TermID              string  `json:"termId"`
	TermTitle           string  `json:"termTitle"`
	YearID              string  `json:"yearId"`
	YearName            string  `json:"yearName"`
	ClassID             string  `json:"classId"`
	ClassCode           string  `json:"classCode"`
	ClassName           string  `json:"className"`
	SectionID           string  `json:"sectionId"`
	SectionCode         string  `json:"sectionCode"`
	SectionName         string  `json:"sectionName"`
	SubjectID           string  `json:"subjectId"`
	SubjectCode         string  `json:"subjectCode"`
	SubjectName         string  `json:"subjectName"`
	TeacherID           *string `json:"teacherId"`
	TeacherName         *string `json:"teacherName"`
	ExamDate            string  `json:"examDate"`
	StartTime           *string `json:"startTime"`
	EndTime             *string `json:"endTime"`
	MaxMarks            int     `json:"maxMarks"`
	PassingMarks        float64 `json:"passingMarks"`
	// GradeScale* is the examination's own override; EffectiveGradeScale* is the override, else the type's scale
	GradeScaleID            *string   `json:"gradeScaleId"`
	GradeScaleCode          *string   `json:"gradeScaleCode"`
	GradeScaleName          *string   `json:"gradeScaleName"`
	EffectiveGradeScaleID   *string   `json:"effectiveGradeScaleId"`
	EffectiveGradeScaleCode *string   `json:"effectiveGradeScaleCode"`
	EffectiveGradeScaleName *string   `json:"effectiveGradeScaleName"`
	CreatedAt               time.Time `json:"createdAt"`
	UpdatedAt               time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no year: it is the term's.
type Input struct {
	Title, ExaminationTypeID, TermID, ClassID, SectionID, SubjectID string
	TeacherID                                                       *string
	ExamDate                                                        string
	StartTime, EndTime                                              *string
	MaxMarks                                                        int
	PassingMarks                                                    float64
	GradeScaleID                                                    *string
}

// Filter narrows a list.
type Filter struct{ YearID, TermID, ExaminationTypeID, ClassID, SectionID, SubjectID, TeacherID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"title": "title", "examDate": "exam_date", "className": "class_name", "sectionName": "section_name", "subjectName": "subject_name",
	"examinationTypeCode": "examination_type_code", "termTitle": "term_title", "createdAt": "created_at"}

// DefaultSort lists in calendar order.
const DefaultSort = "examDate"

func ref(table, col, alias string) string {
	return `(SELECT x.` + col + ` FROM ` + table + ` x WHERE x.tenant_id = examinations.tenant_id AND x.id = examinations.` + alias + `)`
}

var columns = `id::text, title, examination_type_id::text, ` +
	ref("examination_types", "code", "examination_type_id") + ` AS examination_type_code, ` +
	ref("examination_types", "name", "examination_type_id") + ` AS examination_type_name, term_id::text, ` +
	ref("academic_terms", "title", "term_id") + ` AS term_title, year_id::text, ` +
	ref("academic_years", "name", "year_id") + ` AS year_name, class_id::text, ` +
	ref("classes", "code", "class_id") + ` AS class_code, ` + ref("classes", "name", "class_id") + ` AS class_name, section_id::text, ` +
	ref("sections", "code", "section_id") + ` AS section_code, ` + ref("sections", "name", "section_id") + ` AS section_name, subject_id::text, ` +
	ref("subjects", "code", "subject_id") + ` AS subject_code, ` + ref("subjects", "name", "subject_id") + ` AS subject_name, teacher_id::text, ` +
	ref("users", "display_name", "teacher_id") + ` AS teacher_name,
	exam_date::text, to_char(start_time, 'HH24:MI'), to_char(end_time, 'HH24:MI'), max_marks, passing_marks::float8, grade_scale_id::text, ` +
	ref("grade_scales", "code", "grade_scale_id") + `, ` + ref("grade_scales", "name", "grade_scale_id") + `, ` +
	effectiveScale + `::text, ` + effective("code") + `, ` + effective("name") + `, created_at, updated_at`

// effectiveScale is the examination's own scale, else its type's.
const effectiveScale = `COALESCE(examinations.grade_scale_id, (SELECT t.grade_scale_id FROM examination_types t
	WHERE t.tenant_id = examinations.tenant_id AND t.id = examinations.examination_type_id))`

func effective(col string) string {
	return `(SELECT g.` + col + ` FROM grade_scales g WHERE g.tenant_id = examinations.tenant_id AND g.id = ` + effectiveScale + `)`
}

func scan(r resource.Scanner) (Examination, error) {
	var e Examination
	err := r.Scan(&e.ID, &e.Title, &e.ExaminationTypeID, &e.ExaminationTypeCode, &e.ExaminationTypeName, &e.TermID, &e.TermTitle, &e.YearID, &e.YearName,
		&e.ClassID, &e.ClassCode, &e.ClassName, &e.SectionID, &e.SectionCode, &e.SectionName, &e.SubjectID, &e.SubjectCode, &e.SubjectName,
		&e.TeacherID, &e.TeacherName, &e.ExamDate, &e.StartTime, &e.EndTime, &e.MaxMarks, &e.PassingMarks,
		&e.GradeScaleID, &e.GradeScaleCode, &e.GradeScaleName, &e.EffectiveGradeScaleID, &e.EffectiveGradeScaleCode, &e.EffectiveGradeScaleName,
		&e.CreatedAt, &e.UpdatedAt)
	return e, err
}

var timeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Normalise trims and validates one examination on its own; rules that need other records are in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Title = strings.TrimSpace(in.Title)
	in.ExaminationTypeID, in.TermID = strings.TrimSpace(in.ExaminationTypeID), strings.TrimSpace(in.TermID)
	in.ClassID, in.SectionID, in.SubjectID = strings.TrimSpace(in.ClassID), strings.TrimSpace(in.SectionID), strings.TrimSpace(in.SubjectID)
	in.TeacherID, in.StartTime, in.EndTime = crud.TrimPtr(in.TeacherID), crud.TrimPtr(in.StartTime), crud.TrimPtr(in.EndTime)
	in.GradeScaleID = crud.TrimPtr(in.GradeScaleID)
	in.ExamDate = strings.TrimSpace(in.ExamDate)
	errs.Required("title", "a title", in.Title, 150)
	refs.Require(&errs, "examinationTypeId", "an examination type", in.ExaminationTypeID)
	refs.Require(&errs, "termId", "an academic term", in.TermID)
	refs.Require(&errs, "classId", "a class", in.ClassID)
	refs.Require(&errs, "sectionId", "a section", in.SectionID)
	refs.Require(&errs, "subjectId", "a subject", in.SubjectID)
	for _, r := range []struct {
		field string
		v     *string
	}{{"teacherId", in.TeacherID}, {"gradeScaleId", in.GradeScaleID}} {
		if r.v != nil && !refs.IsUUID(*r.v) {
			errs.Add(r.field, "invalid", "This is not a valid id.")
		}
	}
	if _, err := time.Parse(crud.DateLayout, in.ExamDate); err != nil {
		errs.Add("examDate", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	timesOK := true
	for _, t := range []struct {
		field string
		v     *string
	}{{"startTime", in.StartTime}, {"endTime", in.EndTime}} {
		if t.v != nil && !timeRE.MatchString(*t.v) {
			errs.Add(t.field, "invalid_time", "Enter the time as HH:MM, for example 09:30.")
			timesOK = false
		}
	}
	if timesOK && in.EndTime != nil {
		if in.StartTime == nil {
			errs.Add("startTime", "required", "Enter the start time as well.")
		} else if *in.EndTime <= *in.StartTime { // HH:MM compares correctly as text
			errs.Add("endTime", "before_start", "The end time must be after the start time.")
		}
	}
	errs.Range("maxMarks", "maximum marks", in.MaxMarks, 1, MaxMarks)
	in.PassingMarks = marks.Passing(&errs, "passingMarks", in.PassingMarks, in.MaxMarks)
	return in, errs.OrNil()
}

// scopeSQL is true when the examination's class section is one of the bound class-section mappings.
const scopeSQL = `EXISTS (SELECT 1 FROM class_section_mappings csm WHERE csm.tenant_id = examinations.tenant_id
	AND csm.year_id = examinations.year_id AND csm.class_id = examinations.class_id AND csm.section_id = examinations.section_id
	AND csm.deleted_at IS NULL AND csm.id::text = ANY(?))`

// restrict narrows reads to the caller's class sections, when the access check put such a limit on the context.
func restrict(ctx context.Context) (resource.Cond, bool) {
	ids, ok := scope.ClassSections(ctx)
	if !ok {
		return resource.Cond{}, false
	}
	return resource.Cond{SQL: scopeSQL, Args: []any{ids}}, true
}

// visible is true when the live examination id exists and is inside the caller's limit (if any).
func visible(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	c, limited := restrict(ctx)
	if !limited {
		return true, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM examinations WHERE id::text = $1 AND deleted_at IS NULL AND `+strings.Replace(c.SQL, "?", "$2", 1)+`)`, id, c.Args[0]).Scan(&ok)
	return ok, err
}

// sectionMapping returns the class-section mapping of the class section in the year, or "" when it is not mapped or,
// for a caller limited to class sections, is not one of theirs.
func sectionMapping(ctx context.Context, tx pgx.Tx, yearID, classID, sectionID string) (string, error) {
	var mapping string
	err := tx.QueryRow(ctx, `SELECT id::text FROM class_section_mappings WHERE year_id::text = $1 AND class_id::text = $2 AND section_id::text = $3 AND deleted_at IS NULL`,
		yearID, classID, sectionID).Scan(&mapping)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return mapping, nil
	}
	for _, id := range ids {
		if id == mapping {
			return mapping, nil
		}
	}
	return "", nil
}

// teacherAssigned is true when the user holds a class assignment (IAM-03) to the class-section mapping that has not
// ended. One that starts later counts: a school may name the teacher of next term's paper ahead of time.
func teacherAssigned(ctx context.Context, tx pgx.Tx, userID, mapping string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scope_assignments WHERE user_id::text = $1 AND scope_type = 'class_section'
		AND scope_ref = $2 AND (ends_at IS NULL OR ends_at > now()))`, userID, mapping).Scan(&ok)
	return ok, err
}

// keepsTeacher is true when the examination being edited already has this teacher on this class section, so editing
// other fields still works after the teacher's class assignment ended.
func keepsTeacher(ctx context.Context, tx pgx.Tx, id, teacherID, mapping string) (bool, error) {
	if id == "" {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM examinations e JOIN class_section_mappings m ON m.tenant_id = e.tenant_id
		AND m.year_id = e.year_id AND m.class_id = e.class_id AND m.section_id = e.section_id
		WHERE e.id::text = $1 AND e.teacher_id::text = $2 AND m.id::text = $3)`, id, teacherID, mapping).Scan(&ok)
	return ok, err
}

// keeps is true when the examination being edited already has this value in column col, so editing other fields
// still works after the type became inactive or the teacher left; only a new value must pass the stricter rule.
func keeps(ctx context.Context, tx pgx.Tx, id, col, value string) bool {
	if id == "" {
		return false
	}
	var current *string
	if err := tx.QueryRow(ctx, `SELECT `+col+`::text FROM examinations WHERE id = $1::uuid`, id).Scan(&current); err != nil {
		return false
	}
	return current != nil && strings.EqualFold(*current, value)
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	if id != "" {
		ok, err := visible(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
	}
	var fe crud.FieldErrors
	var yearID, termStart, termEnd string
	err := tx.QueryRow(ctx, `SELECT year_id::text, start_date::text, end_date::text FROM academic_terms WHERE id::text = $1 AND deleted_at IS NULL`, in.TermID).
		Scan(&yearID, &termStart, &termEnd)
	if errors.Is(err, pgx.ErrNoRows) {
		fe.Add("termId", "not_found", "This academic term does not exist.")
	} else if err != nil {
		return err
	}
	var typeStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM examination_types WHERE id::text = $1 AND deleted_at IS NULL`, in.ExaminationTypeID).Scan(&typeStatus)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fe.Add("examinationTypeId", "not_found", "This examination type does not exist.")
	case err != nil:
		return err
	case typeStatus != "active" && !keeps(ctx, tx, id, "examination_type_id", in.ExaminationTypeID):
		fe.Add("examinationTypeId", "inactive", "This examination type is inactive. Choose an active one.")
	}
	for _, r := range []struct{ field, table, id string }{{"classId", "classes", in.ClassID}, {"sectionId", "sections", in.SectionID}, {"subjectId", "subjects", in.SubjectID}} {
		if err := refs.Live(ctx, tx, &fe, r.field, r.table, r.id); err != nil {
			return err
		}
	}
	if in.TeacherID != nil && !keeps(ctx, tx, id, "teacher_id", *in.TeacherID) {
		ok, err := colleagues.Is(ctx, tx, *in.TeacherID)
		if err != nil {
			return err
		}
		if !ok {
			fe.Add("teacherId", "not_found", "This person is not an active staff member of this institute.")
		}
	}
	if in.GradeScaleID != nil {
		if err := gradescales.Choose(ctx, tx, &fe, "gradeScaleId", *in.GradeScaleID, "examinations", id); err != nil {
			return err
		}
	}
	if len(fe) > 0 {
		return fe
	}
	if in.ExamDate < termStart || in.ExamDate > termEnd { // ISO dates compare correctly as text
		fe.Add("examDate", "outside_term", "The date must be inside the academic term ("+termStart+" to "+termEnd+").")
	}
	mapping, err := sectionMapping(ctx, tx, yearID, in.ClassID, in.SectionID)
	if err != nil {
		return err
	}
	if mapping == "" {
		fe.Add("sectionId", "not_mapped", "This section is not mapped to this class in the term's academic year.")
		return fe
	}
	if in.TeacherID != nil {
		assigned, err := keepsTeacher(ctx, tx, id, *in.TeacherID, mapping)
		if err != nil {
			return err
		}
		if !assigned {
			if assigned, err = teacherAssigned(ctx, tx, *in.TeacherID, mapping); err != nil {
				return err
			}
		}
		if !assigned {
			fe.Add("teacherId", "not_assigned", "This teacher is not assigned to this class section. Assign them under Class assignments first.")
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[Examination, Input]{
	Table: "examinations", Action: "examinations", ResourceType: "examination",
	Columns: columns, Scan: scan, ID: func(e Examination) string { return e.ID },
	// year_id is set by the database from the term
	WriteColumns: []string{"title", "examination_type_id", "term_id", "class_id", "section_id", "subject_id", "teacher_id", "exam_date", "start_time", "end_time", "max_marks", "passing_marks", "grade_scale_id"},
	Args: func(in Input) []any {
		return []any{in.Title, in.ExaminationTypeID, in.TermID, in.ClassID, in.SectionID, in.SubjectID, in.TeacherID, in.ExamDate, in.StartTime, in.EndTime, in.MaxMarks, in.PassingMarks, in.GradeScaleID}
	},
	SearchColumns: []string{"title", ref("subjects", "name", "subject_id"), ref("classes", "name", "class_id")},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		ok, err := visible(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return nil
	},
	Constraints: map[string]crud.FieldError{
		"examinations_tenant_id_examination_type_id_fkey": {Field: "examinationTypeId", Code: "not_found", Message: "This examination type does not exist."},
		"examinations_tenant_id_term_id_fkey":             {Field: "termId", Code: "not_found", Message: "This academic term does not exist."},
		"examinations_tenant_id_class_id_fkey":            {Field: "classId", Code: "not_found", Message: "This class does not exist."},
		"examinations_tenant_id_section_id_fkey":          {Field: "sectionId", Code: "not_found", Message: "This section does not exist."},
		"examinations_tenant_id_subject_id_fkey":          {Field: "subjectId", Code: "not_found", Message: "This subject does not exist."},
		"examinations_tenant_id_teacher_id_fkey":          {Field: "teacherId", Code: "not_found", Message: "This staff member does not exist."},
		"examinations_grade_scale_fkey":                   {Field: "gradeScaleId", Code: "not_found", Message: "This grade scale does not exist."},
	},
}

// Service reads and writes examinations.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Examination, Input] {
	return resource.Store[Examination, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of examinations, narrowed to the caller's class sections when they are limited to some.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Examination], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"year_id::text", f.YearID}, {"term_id::text", f.TermID}, {"examination_type_id::text", f.ExaminationTypeID},
		{"class_id::text", f.ClassID}, {"section_id::text", f.SectionID}, {"subject_id::text", f.SubjectID}, {"teacher_id::text", f.TeacherID}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	if c, limited := restrict(ctx); limited {
		conds = append(conds, c)
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one examination; one outside the caller's class sections is not found.
func (s Service) Get(ctx context.Context, id string) (Examination, error) {
	var out Examination
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := visible(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		out, err = s.store().GetIn(ctx, tx, id)
		return err
	})
	return out, err
}

// Create adds an examination.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Examination, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an examination's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Examination, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an examination.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
