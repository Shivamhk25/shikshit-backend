-- Report card templates (CRT-04): how a school's report card looks (which blocks print, who signs, the headings of
-- the marks, co-scholastic and non-scholastic grids). The report cards themselves (CRT-02) come later and will read
-- these settings; nothing here decides marks, grades or results. Headings and notes are plain text, never HTML; the
-- service refuses tags and the checks below are a backstop. Templates are school data, institute-wide.
-- Permissions crt.report_card_templates.* already exist (000007); Principal and Registrar manage them (crt.*.*), a
-- Teacher reads them (crt.*.view), the Admin through its *.*.* grant.
--
-- class_id is optional: null means the template suits every class. term_ids are the academic terms the template
-- covers (empty: any term). An array, not a join table, so the row is written and audited in one statement; the
-- service checks that every id is a live term of this institute and that they share one academic year, and reads
-- show only live terms (a deleted term drops out on its own). signatures are codes from a fixed list
-- (GET /report-card-templates/signature-options), in print order.

CREATE TABLE report_card_templates (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code                     text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    title                    text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    class_id                 uuid,
    term_ids                 uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(term_ids) <= 12),
    show_attendance          boolean NOT NULL DEFAULT false,
    show_grade_legend        boolean NOT NULL DEFAULT false,
    show_student_photo       boolean NOT NULL DEFAULT false,
    show_board_logo          boolean NOT NULL DEFAULT false,
    signatures               text[] NOT NULL DEFAULT '{}' CHECK (cardinality(signatures) <= 4
                                 AND signatures <@ ARRAY['class_teacher', 'principal', 'parent', 'exam_controller']),
    class_teacher_blank_line boolean NOT NULL DEFAULT false,
    print_digital_signatures boolean NOT NULL DEFAULT false,
    footer_note              text CHECK (footer_note IS NULL OR length(footer_note) <= 500),
    description              text CHECK (description IS NULL OR length(description) <= 500),
    marks_heading            text CHECK (marks_heading IS NULL OR length(marks_heading) <= 100),
    co_scholastic_heading    text CHECK (co_scholastic_heading IS NULL OR length(co_scholastic_heading) <= 100),
    non_scholastic_heading   text CHECK (non_scholastic_heading IS NULL OR length(non_scholastic_heading) <= 100),
    status                   text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    created_by               uuid,
    updated_by               uuid,
    deleted_at               timestamptz,
    UNIQUE (tenant_id, id),
    CONSTRAINT report_card_templates_class_fk FOREIGN KEY (tenant_id, class_id) REFERENCES classes (tenant_id, id),
    CHECK (NOT class_teacher_blank_line OR 'class_teacher' = ANY (signatures)),
    CHECK (concat_ws(' ', footer_note, description, marks_heading, co_scholastic_heading, non_scholastic_heading) !~ '<\s*/?\s*[A-Za-z!?]')
);
COMMENT ON TABLE report_card_templates IS 'Layout settings of report cards (CRT-04); plain text, never HTML. Used by report cards (CRT-02, later).';
CREATE UNIQUE INDEX report_card_templates_tenant_code_uq ON report_card_templates (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE INDEX report_card_templates_class_idx ON report_card_templates (tenant_id, class_id) WHERE deleted_at IS NULL;
CREATE TRIGGER report_card_templates_updated_at BEFORE UPDATE ON report_card_templates FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE report_card_templates ENABLE ROW LEVEL SECURITY;
CREATE POLICY report_card_templates_tenant ON report_card_templates USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
