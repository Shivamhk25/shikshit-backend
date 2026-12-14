UPDATE permissions SET sensitive = false WHERE code LIKE 'att.staff_attendance.%';
DELETE FROM role_permissions WHERE permission_code = 'att.staff_attendance_notes.view';
DELETE FROM role_template_permissions WHERE permission_code = 'att.staff_attendance_notes.view';
DELETE FROM permissions WHERE code = 'att.staff_attendance_notes.view';
DROP TABLE IF EXISTS staff_attendance_entries;
