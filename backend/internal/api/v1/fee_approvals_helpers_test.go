package apiv1_test

import (
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// secondAccountant signs in a second user with the Accountant role ("acc2"), created on first use: refunds and
// declarations need someone other than the requester to approve them.
func (s accessStack) secondAccountant(t *testing.T) string {
	t.Helper()
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM users WHERE tenant_id = $1 AND username = 'acc2'`, s.tenantID).Scan(&n)
	if n == 0 {
		hash, _ := identity.HashPassword(password)
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'acc2', 'acc2', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'accountant'`, s.tenantID, uid); err != nil {
			t.Fatal(err)
		}
	}
	return s.signIn(t, "acc2").AccessToken
}

// approvalOf returns the id of the open approval request about subject (a refund or declaration id).
func (s accessStack) approvalOf(t *testing.T, subject string) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM approval_requests WHERE tenant_id = $1 AND subject_id = $2 AND status = 'pending'`, s.tenantID, subject).Scan(&id); err != nil {
		t.Fatalf("no open approval request for %s: %v", subject, err)
	}
	return id
}

// decide approves or rejects (action "approve" or "reject") the open request about subject as tok, and returns the code.
func (s accessStack) decide(t *testing.T, tok, subject, action string) int {
	t.Helper()
	body := `{"comment":"checked"}`
	return s.call("POST", "/approvals/"+s.approvalOf(t, subject)+"/"+action, tok, body).Code
}

// approveAll approves, as the second accountant, every listed subject; a refusal fails the test.
func (s accessStack) approveAll(t *testing.T, subjects ...string) {
	t.Helper()
	tok := s.secondAccountant(t)
	for _, id := range subjects {
		if code := s.decide(t, tok, id, "approve"); code != http.StatusOK {
			t.Fatalf("approve %s = %d", id, code)
		}
	}
}

// sectionApprover signs in a user ("secapp") holding permission only for class sections, never the whole school.
func (s accessStack) sectionApprover(t *testing.T, permission string) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var rid, uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'secapp', 'secapp') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, $3, 'class_section')`, s.tenantID, rid, permission); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'secapp', 'secapp', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
		t.Fatal(err)
	}
	return s.signIn(t, "secapp").AccessToken
}
