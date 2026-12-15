package search_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fnd/search"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Run(m)) }

var bg = context.Background()

func allTypes(ctx context.Context) []search.Source {
	var out []search.Source
	for _, t := range []search.Type{search.Student, search.Guardian, search.Class, search.Staff} {
		out = append(out, search.Source{Type: t, Ctx: ctx})
	}
	return out
}

func TestSearchOnlyReadsTheCallersInstituteAndClampsTheLimit(t *testing.T) {
	f := modtest.New(t)
	for _, tn := range []string{f.Alpha.ID, f.Bravo.ID} {
		if _, err := f.Admin.Exec(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth)
			SELECT $1, 'S-' || n, 'Meera ' || n, 'female', DATE '2015-01-01' FROM generate_series(1, 30) n`, tn); err != nil {
			t.Fatal(err)
		}
	}
	ctx := modtest.In(f.Alpha)
	got, err := search.Service{DB: f.App}.Search(ctx, f.Actor, "meera", 500, allTypes(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Type != search.Student || len(got[0].Hits) != search.MaxLimit {
		t.Fatalf("groups = %+v, want one student group of %d", got, search.MaxLimit)
	}
	var n int
	if err := f.Admin.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE tenant_id = $1`, f.Bravo.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows logged for the other institute = %d (%v)", n, err)
	}
	// LIKE wildcards in the query are literal
	if got, _ := (search.Service{DB: f.App}).Search(ctx, f.Actor, "me%ra", 5, allTypes(ctx)); len(got) != 0 {
		t.Errorf("a %% in the query matched: %+v", got)
	}
	if _, err := search.Validate(" a "); err == nil {
		t.Error("a one-character query was accepted")
	}
}

// TestSearchScansOnlyTheCallersRows: contains-matching cannot use a trigram index under row-level security (LIKE is not
// leakproof), so the plan must at least reach the table through the tenant_id index, never a sequential scan of every
// institute's rows. Alpha is a small share of the table, as a school is of the platform.
func TestSearchScansOnlyTheCallersRows(t *testing.T) {
	f := modtest.New(t)
	for tn, rows := range map[string]int{f.Alpha.ID: 5000, f.Bravo.ID: 60000} {
		if _, err := f.Admin.Exec(bg, `INSERT INTO students (tenant_id, registration_code, first_name, last_name, gender, date_of_birth)
			SELECT $1, 'R' || n, md5(n::text), md5((n + 7)::text), 'male', DATE '2012-01-01' FROM generate_series(1, $2::int) n`, tn, rows); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Admin.Exec(bg, `INSERT INTO guardians (tenant_id, name, phone) SELECT $1, md5(n::text), '98' || lpad(n::text, 8, '0') FROM generate_series(1, $2::int) n`, tn, rows); err != nil {
			t.Fatal(err)
		}
	}
	for _, tbl := range []string{"students", "guardians"} {
		if _, err := f.Admin.Exec(bg, "ANALYZE "+tbl); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		typ   search.Type
		table string
	}{{search.Student, "students"}, {search.Guardian, "guardians"}} {
		var plan string
		err := tenancy.WithTenantTx(modtest.In(f.Alpha), f.App, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF) "+search.SQL(c.typ), "%c4ca4238a0%", "c4ca4238a0%", 5)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var l string
				if err := rows.Scan(&l); err != nil {
					return err
				}
				plan += l + "\n"
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plan, "Seq Scan on "+c.table) || !strings.Contains(plan, "Index Cond: (tenant_id") {
			t.Errorf("%s plan is not bound to the tenant index:\n%s", c.typ, plan)
		}
		t.Logf("%s plan:\n%s", c.typ, plan)
	}
}
