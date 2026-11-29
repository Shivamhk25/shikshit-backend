package feecollection

// The ledger is what every enrolled student is billed, given off and has paid, per fee schedule and fee type, worked out
// in one query with the same rules as a counter's dues (dues.go), so the register (FEE-17) and the insights (FEE-07) add
// up to what the counter shows:
//   - only active schedules of the year; each schedule fee type is billed at the class amount (FEE-11), by applicability
//     (new students: admitted on or after the year began; optional: an active election, FEE-05);
//   - concessions in force on the schedule's due date: fixed paise plus a percentage of the gross (rounded down, at most
//     100%), never above the gross;
//   - paid: fee-head lines of receipts for that schedule, leaving out cancelled receipts (FEE-16). Refunds keep a fee
//     settled, so they do not change it.
//
// Late fees are left out: they accrue only on the day a payment is taken (see dues.go) and are reported as collected.
//
// Parameters: $1 year id, $2 schedule id or ”, $3 class id or ”, $4 section id or ”. The CTE is called ledger, with
// columns student_id, class_id, section_id, schedule_id, fee_type_id, gross, concession, paid.
const ledgerCTE = `
sch AS (
	SELECT s.id, s.tenant_id, s.year_id, s.due_date, y.start_date AS year_start
	FROM fee_schedules s JOIN academic_years y ON y.tenant_id = s.tenant_id AND y.id = s.year_id
	WHERE s.deleted_at IS NULL AND s.status = 'active' AND s.year_id::text = $1 AND ($2 = '' OR s.id::text = $2)
),
enr AS (
	SELECT e.tenant_id, e.student_id, e.class_id, e.section_id, st.admission_date
	FROM student_enrollments e JOIN students st ON st.tenant_id = e.tenant_id AND st.id = e.student_id AND st.deleted_at IS NULL
	WHERE e.year_id::text = $1 AND e.status = 'enrolled' AND e.deleted_at IS NULL AND ($3 = '' OR e.class_id::text = $3) AND ($4 = '' OR e.section_id::text = $4)
),
base AS (
	SELECT e.tenant_id, e.student_id, e.class_id, e.section_id, s.id AS schedule_id, s.due_date, ft.id AS fee_type_id, fs.amount AS gross
	FROM sch s
	JOIN fee_schedule_fee_types x ON x.tenant_id = s.tenant_id AND x.schedule_id = s.id
	JOIN fee_types ft ON ft.tenant_id = x.tenant_id AND ft.id = x.fee_type_id AND ft.deleted_at IS NULL
	JOIN enr e ON e.tenant_id = s.tenant_id
	JOIN fee_structures fs ON fs.tenant_id = ft.tenant_id AND fs.fee_type_id = ft.id AND fs.year_id = s.year_id AND fs.class_id = e.class_id
	WHERE CASE ft.applicability
		WHEN 'all' THEN TRUE
		WHEN 'new_students' THEN COALESCE(e.admission_date >= s.year_start, FALSE)
		WHEN 'existing_students' THEN NOT COALESCE(e.admission_date >= s.year_start, FALSE)
		WHEN 'optional' THEN EXISTS (SELECT 1 FROM student_fee_elections el WHERE el.tenant_id = e.tenant_id AND el.student_id = e.student_id
			AND el.fee_type_id = ft.id AND el.year_id = s.year_id AND el.status = 'active' AND el.deleted_at IS NULL)
		ELSE FALSE END
),
ledger AS (
	SELECT b.student_id, b.class_id, b.section_id, b.schedule_id, b.fee_type_id, b.gross,
		LEAST(b.gross, COALESCE(c.fixed, 0) + (b.gross * LEAST(COALESCE(c.pct, 0), 10000)) / 10000) AS concession,
		COALESCE(p.paid, 0) AS paid
	FROM base b
	LEFT JOIN LATERAL (
		SELECT sum(sc.value) FILTER (WHERE ct.value_type = 'fixed') AS fixed, sum(sc.value) FILTER (WHERE ct.value_type = 'percentage') AS pct
		FROM student_concessions sc
		JOIN concession_types ct ON ct.tenant_id = sc.tenant_id AND ct.id = sc.concession_type_id
		JOIN student_concession_fee_types y ON y.tenant_id = sc.tenant_id AND y.concession_id = sc.id
		WHERE sc.tenant_id = b.tenant_id AND sc.student_id = b.student_id AND y.fee_type_id = b.fee_type_id AND sc.status = 'active' AND sc.deleted_at IS NULL
		AND sc.effective_from <= b.due_date AND (sc.effective_until IS NULL OR sc.effective_until >= b.due_date)
	) c ON TRUE
	LEFT JOIN LATERAL (
		SELECT sum(l.amount) AS paid FROM fee_receipt_lines l JOIN fee_receipts r ON r.tenant_id = l.tenant_id AND r.id = l.receipt_id
		WHERE r.tenant_id = b.tenant_id AND r.student_id = b.student_id AND r.schedule_id = b.schedule_id AND l.kind = 'fee' AND l.fee_type_id = b.fee_type_id
		AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation')
	) p ON TRUE
)`
