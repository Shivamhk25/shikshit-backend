-- Removes the Student role grants made by linking (reason 'student_link'), whether this migration or a later link made
-- them. Grants an admin assigned by hand have another reason and stay.
DELETE FROM user_roles WHERE reason = 'student_link';
