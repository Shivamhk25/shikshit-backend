-- Homework from home (SLF-05): a parent or a student hands in work for a published assignment through self-service,
-- into the same assignment_submissions row the school's staff list shows (ASG-03), one per student and assignment.
--   content       the text they wrote (files are a follow-up); NULL for work the school recorded
--   source        'school' when staff recorded it (ASG-03), 'family' when a parent or the student handed it in
--   submitted_at  when the family last handed it in; NULL for work the school recorded (submitted_on stays the date)
-- The account that handed it in is updated_by, as for every write. The Parent and Student role templates already
-- hold slf.*.* (000006), so no permission is seeded here.

ALTER TABLE assignment_submissions
    ADD COLUMN content      text CHECK (content IS NULL OR length(content) <= 4000),
    ADD COLUMN source       text NOT NULL DEFAULT 'school' CHECK (source IN ('school', 'family')),
    ADD COLUMN submitted_at timestamptz,
    ADD CONSTRAINT assignment_submissions_family_ck CHECK (source = 'school' OR (content IS NOT NULL AND submitted_at IS NOT NULL));

COMMENT ON COLUMN assignment_submissions.content IS 'The text a parent or the student handed in through self-service (SLF-05). Personal data of a child.';
COMMENT ON COLUMN assignment_submissions.source IS 'school: recorded by staff (ASG-03); family: handed in by a parent or the student (SLF-05).';
COMMENT ON COLUMN assignment_submissions.submitted_at IS 'When the family last handed the work in (SLF-05); NULL for work the school recorded.';
