DELETE FROM role_permissions WHERE permission_code IN ('slf.ptm_booking.view', 'slf.ptm_booking.create') AND scope = 'own_children'
  AND role_id IN (SELECT id FROM roles WHERE template_code = 'parent');
DELETE FROM role_template_permissions WHERE template_code = 'parent' AND permission_code IN ('slf.ptm_booking.view', 'slf.ptm_booking.create');
DROP TABLE IF EXISTS ptm_bookings;
DROP TABLE IF EXISTS ptm_slots;
DROP TABLE IF EXISTS ptm_events;
