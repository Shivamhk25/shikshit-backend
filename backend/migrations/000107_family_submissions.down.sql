-- Drops what the family handed in (text and time); the submission rows themselves stay, as school-recorded work.
ALTER TABLE assignment_submissions
    DROP CONSTRAINT IF EXISTS assignment_submissions_family_ck,
    DROP COLUMN IF EXISTS submitted_at,
    DROP COLUMN IF EXISTS source,
    DROP COLUMN IF EXISTS content;
