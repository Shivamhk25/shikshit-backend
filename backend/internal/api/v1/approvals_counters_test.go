package apiv1_test

import (
	"net/http"
	"testing"
)

type inboxCountsOut struct {
	Items []approvalOut `json:"items"`
	Page  struct{ Total int }
	Count []struct {
		TypeKey   string `json:"typeKey"`
		TypeTitle string `json:"typeTitle"`
		Count     int    `json:"count"`
	} `json:"counts"`
}

func (s usersStack) inboxCounts(t *testing.T, token, query string) inboxCountsOut {
	t.Helper()
	rec := s.do(http.MethodGet, alphaHost, "/approvals"+query, token, "")
	want(t, rec, http.StatusOK, "")
	return decode[inboxCountsOut](t, rec)
}

// byType flattens the counters to key -> count and checks they are listed by type title.
func (o inboxCountsOut) byType(t *testing.T) map[string]int {
	t.Helper()
	m := map[string]int{}
	prev := ""
	for _, c := range o.Count {
		if c.TypeTitle < prev || c.Count < 1 || c.TypeTitle == "" {
			t.Fatalf("counters must be ordered by title, with titles and no zero rows: %+v", o.Count)
		}
		prev = c.TypeTitle
		m[c.TypeKey] = c.Count
	}
	return m
}

func sameCounts(got, wantCounts map[string]int) bool {
	if len(got) != len(wantCounts) {
		return false
	}
	for k, v := range wantCounts {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestInboxCountersFollowWhatTheCallerMayDecide(t *testing.T) {
	s := newUsersStack(t)
	plain, manager, rolemgr, admin := s.signIn(t, alphaHost, "plain", password), s.signIn(t, alphaHost, "manager", password),
		s.signIn(t, alphaHost, "rolemgr", password), s.signIn(t, alphaHost, "admin", password)
	var single []string
	for _, subj := range []string{"c-1", "c-2", "c-3"} {
		single = append(single, s.mustSubmit(t, "plain", "test.single", subj))
	}
	s.mustSubmit(t, "plain", "test.two", "c-4")
	s.mustSubmit(t, "plain", "test.two", "c-5")
	s.mustSubmit(t, "plain", "test.scoped", "cs-1-a")
	s.mustSubmit(t, "plain", "test.scoped", "cs-2-a")
	// the requester's own requests never count, and a caller with no access sees an empty list (not null)
	if got := s.inboxCounts(t, plain, ""); len(got.Count) != 0 || got.Count == nil {
		t.Fatalf("plain counters = %+v", got.Count)
	}
	// each caller is counted by their own access: manager holds iam.users.edit only, admin covers everything
	if got := s.inboxCounts(t, manager, "").byType(t); !sameCounts(got, map[string]int{"test.single": 3, "test.two": 2}) {
		t.Fatalf("manager counters = %v", got)
	}
	if got := s.inboxCounts(t, admin, "").byType(t); !sameCounts(got, map[string]int{"test.single": 3, "test.two": 2, "test.scoped": 2}) {
		t.Fatalf("admin counters = %v", got)
	}
	// scope is applied to the counters like to the list: rolemgr covers class section cs-1 only
	if got := s.inboxCounts(t, rolemgr, "").byType(t); got["test.scoped"] != 1 {
		t.Fatalf("rolemgr counts %d scoped requests, want 1", got["test.scoped"])
	}
	// a delegate is counted for what they may decide through the delegation, never for their own requests
	s.mustSubmit(t, "admin", "test.single", "c-6")
	s.delegate(t, manager, "plain", 1, `"reason":"on leave"`)
	if got := s.inboxCounts(t, plain, "").byType(t); !sameCounts(got, map[string]int{"test.single": 1}) {
		t.Fatalf("delegate counters = %v", got)
	}
	// a decided request leaves the counters
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+single[0]+"/approve", admin, ``), http.StatusOK, "")
	if got := s.inboxCounts(t, manager, "").byType(t); got["test.single"] != 3 {
		t.Fatalf("after a decision manager counts %d, want 3", got["test.single"])
	}
}

func TestInboxTypeFilterNarrowsTheListNotTheCounters(t *testing.T) {
	s := newUsersStack(t)
	manager, plain := s.signIn(t, alphaHost, "manager", password), s.signIn(t, alphaHost, "plain", password)
	for _, subj := range []string{"f-1", "f-2", "f-3"} {
		s.mustSubmit(t, "plain", "test.single", subj)
	}
	s.mustSubmit(t, "plain", "test.two", "f-4")
	full := map[string]int{"test.single": 3, "test.two": 1}

	// filtered and paged: the list and page.total follow the filter, the counters stay the whole inbox
	p1 := s.inboxCounts(t, manager, "?type=test.single&pageSize=2")
	if len(p1.Items) != 2 || p1.Page.Total != 3 || !sameCounts(p1.byType(t), full) {
		t.Fatalf("page 1 = %d items, total %d, counters %v", len(p1.Items), p1.Page.Total, p1.byType(t))
	}
	p2 := s.inboxCounts(t, manager, "?type=test.single&pageSize=2&page=2")
	if len(p2.Items) != 1 || p2.Page.Total != 3 || !sameCounts(p2.byType(t), full) {
		t.Fatalf("page 2 = %d items, total %d, counters %v", len(p2.Items), p2.Page.Total, p2.byType(t))
	}
	for _, it := range append(p1.Items, p2.Items...) {
		if it.TypeKey != "test.single" {
			t.Fatalf("the filter let %s through", it.TypeKey)
		}
	}
	// without the filter the list is unchanged
	if all := s.inboxCounts(t, manager, ""); len(all.Items) != 4 || all.Page.Total != 4 {
		t.Fatalf("unfiltered = %d items, total %d", len(all.Items), all.Page.Total)
	}
	// a known type the caller has nothing of is an empty list; an unknown key is rejected
	if none := s.inboxCounts(t, manager, "?type=test.scoped"); len(none.Items) != 0 || none.Page.Total != 0 || !sameCounts(none.byType(t), full) {
		t.Fatalf("empty type = %+v", none)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/approvals?type=nope", manager, ""), http.StatusBadRequest, "validation_failed")
	// the filter cannot reveal what the caller may not decide
	if got := s.inboxCounts(t, plain, "?type=test.single"); len(got.Items) != 0 || len(got.Count) != 0 {
		t.Fatalf("plain = %+v", got)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/approvals", "", ""), http.StatusUnauthorized, "")
}
