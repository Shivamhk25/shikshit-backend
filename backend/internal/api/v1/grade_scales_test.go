package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestGradeScalesAreSchoolDefinedBandsThatNeverOverlap: a scale is a list of bands the school defines; bands of one
// scale may not overlap (both ends are included), a band's top may not be below its bottom, grades are unique within a
// scale, and the same range may be reused in another scale. The Registrar reads but cannot write; deleting a scale
// takes its bands with it.
func TestGradeScalesAreSchoolDefinedBandsThatNeverOverlap(t *testing.T) {
	s := newAccessStack(t)
	boss, registrar, accountant := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST %s %s = %d %s", path, b, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	nine := mk("/grade-scales", `{"code":"SEC9","name":"Secondary 9-point"}`)
	five := mk("/grade-scales", `{"code":"PRI5","name":"Primary 5-point"}`)
	band := func(scale, grade string, lo, hi int, extra string) string {
		return fmt.Sprintf(`{"scaleId":%q,"grade":%q,"minPercent":%d,"maxPercent":%d%s}`, scale, grade, lo, hi, extra)
	}
	a1 := mk("/grade-scale-bands", band(nine, "A1", 9100, 10000, `,"gradePoint":10,"color":"#2E7D32","remarks":"Outstanding"`))
	a2 := mk("/grade-scale-bands", band(nine, "A2", 8100, 9099, `,"gradePoint":9.5`))
	mk("/grade-scale-bands", band(five, "A", 8100, 10000, ""))

	for name, b := range map[string]string{
		"overlaps the top band":   band(nine, "B1", 9000, 9200, ""),
		"touches an end included": band(nine, "B1", 7100, 8100, ""),
		"inside another band":     band(nine, "B1", 8500, 8600, ""),
		"covers other bands":      band(nine, "B1", 0, 10000, ""),
		"top below bottom":        band(nine, "B1", 7000, 6000, ""),
		"above 100%":              band(nine, "B1", 7000, 10001, ""),
		"duplicate grade":         band(nine, "a1", 0, 100, ""),
		"too precise grade point": band(nine, "B1", 7100, 8099, `,"gradePoint":3.333`),
		"bad colour":              band(nine, "B1", 7100, 8099, `,"color":"green"`),
		"unknown scale":           band("00000000-0000-0000-0000-000000000001", "B1", 7100, 8099, ""),
	} {
		if r := s.call("POST", "/grade-scale-bands", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("POST", "/grade-scale-bands", boss, band(nine, "B1", 9000, 9200, "")); !strings.Contains(r.Body.String(), "overlaps_band") {
		t.Errorf("overlap error = %s", r.Body)
	}
	// a band may be saved again with its own range (it does not overlap itself), and moved into a free range
	if r := s.call("PUT", "/grade-scale-bands/"+a2, boss, band(nine, "A2", 8100, 9099, `,"gradePoint":9`)); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"gradePoint":9`) {
		t.Errorf("save in place = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/grade-scale-bands/"+a2, boss, band(nine, "A2", 9100, 9200, "")); r.Code != http.StatusBadRequest {
		t.Errorf("move onto A1 = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/grade-scale-bands/"+a2, boss, band(nine, "A2", 8000, 9100, "")); r.Code != http.StatusBadRequest {
		t.Errorf("move to touch A1 = %d %s", r.Code, r.Body)
	}
	// highest band first
	list := decode[struct {
		Items []struct {
			Grade      string
			GradePoint *float64
		}
		Page struct{ Total int }
	}](t, s.call("GET", "/grade-scale-bands?scaleId="+nine, registrar, ""))
	if list.Page.Total != 2 || list.Items[0].Grade != "A1" || list.Items[1].Grade != "A2" || list.Items[0].GradePoint == nil || *list.Items[0].GradePoint != 10 {
		t.Errorf("bands = %+v", list)
	}
	if r := s.call("GET", "/grade-scales/"+nine, registrar, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"bandCount":2`) {
		t.Errorf("scale = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"POST", "/grade-scales", `{"code":"X","name":"X"}`}, {"POST", "/grade-scale-bands", band(nine, "C", 0, 100, "")}, {"PUT", "/grade-scale-bands/" + a1, band(nine, "A1", 9100, 10000, "")}, {"DELETE", "/grade-scales/" + nine, ""}} {
		if r := s.call(o[0], o[1], registrar, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("registrar %s %s = %d, want 403", o[0], o[1], r.Code)
		}
	}
	for _, p := range []string{"/grade-scales", "/grade-scale-bands"} {
		if r := s.call("GET", p, accountant, ""); r.Code != http.StatusForbidden {
			t.Errorf("accountant %s = %d, want 403", p, r.Code)
		}
	}
	if r := s.call("POST", "/grade-scales", boss, `{"code":"sec9","name":"Copy"}`); r.Code != http.StatusBadRequest {
		t.Errorf("duplicate scale code = %d", r.Code)
	}
	if r := s.call("DELETE", "/grade-scales/"+nine, boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete scale = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/grade-scale-bands/"+a1, boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("band of a deleted scale = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/grade-scale-bands", boss, band(nine, "B1", 0, 100, "")); r.Code != http.StatusBadRequest {
		t.Errorf("band on a deleted scale = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type IN ('grade_scale', 'grade_scale_band')`).Scan(&n)
	if n < 6 {
		t.Errorf("audit rows = %d, want at least 6", n)
	}
}
