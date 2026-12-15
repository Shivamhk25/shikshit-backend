package placeholders

import (
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

func TestCheckAcceptsKnownPlaceholdersAndPlainText(t *testing.T) {
	for _, text := range []string{
		"This is to certify that {{student.name}} of {{ student.className }} is a bonafide student.",
		"No placeholders at all.\n\nA second paragraph.",
		"Children under 5 < 6 years, and a single {brace} are ordinary text.",
	} {
		var errs crud.FieldErrors
		Check(&errs, "body", text, Certificate)
		if len(errs) != 0 {
			t.Errorf("%q refused: %v", text, errs)
		}
	}
}

func TestCheckRefusesUnknownPlaceholdersMarkupAndBrokenBraces(t *testing.T) {
	for text, want := range map[string]string{
		"Dear {{student.name}}, your {{student.religion}} and {{fee.total}}": "unknown_placeholder",
		"Hello {{}}":                          "unknown_placeholder",
		"<b>{{student.name}}</b>":             "markup_not_allowed",
		"Hi <script>alert(1)</script>":        "markup_not_allowed",
		"a comment <!-- x -->":                "markup_not_allowed",
		"Dear {{student.name":                 "unclosed_placeholder",
		"Dear student.name}} and more":        "unclosed_placeholder",
		"{{student.name}} {{school.name}} }}": "unclosed_placeholder",
	} {
		var errs crud.FieldErrors
		Check(&errs, "body", text, Certificate)
		if len(errs) != 1 || errs[0].Code != want || errs[0].Field != "body" {
			t.Errorf("%q: errors %v, want one %s on body", text, errs, want)
		}
	}
	// the message names every unknown placeholder, once, so the editor can point at them
	var errs crud.FieldErrors
	Check(&errs, "body", "{{student.religion}} {{ student.religion }} {{fee.total}} {{student.name}}", Certificate)
	if len(errs) != 1 || !strings.Contains(errs[0].Message, "{{student.religion}}, {{fee.total}}") || strings.Contains(errs[0].Message, "student.name") {
		t.Errorf("message = %v", errs)
	}
}

func TestEveryKindHasTokensAndNamesAreUnique(t *testing.T) {
	lists := map[string][]Placeholder{"certificate": Certificate}
	for _, k := range Kinds {
		if len(Tokens[k]) == 0 {
			t.Errorf("kind %s has no tokens", k)
		}
		lists[k] = Tokens[k]
	}
	if len(Tokens) != len(Kinds) {
		t.Errorf("Tokens has %d kinds, Kinds %d", len(Tokens), len(Kinds))
	}
	for name, l := range lists {
		seen := map[string]bool{}
		for _, p := range l {
			if seen[p.Name] || p.Label == "" || p.Example == "" || strings.ContainsAny(p.Name, "{} ") {
				t.Errorf("%s: bad or duplicate placeholder %+v", name, p)
			}
			seen[p.Name] = true
		}
	}
}

// Founder answer A-37 (e), recorded in shikshit-company PR #34 (chore/approvals-exm-asg-trn): a certificate may show the APAAR ID, never a phone number or an email address.
func TestCertificatesMayShowTheAPAARIDButNoContactDetails(t *testing.T) {
	var errs crud.FieldErrors
	Check(&errs, "body", "{{student.name}}, APAAR ID {{student.apaarId}}", Certificate)
	if len(errs) != 0 {
		t.Errorf("APAAR ID refused: %v", errs)
	}
	for _, p := range Certificate {
		if p.Name == "student.apaarId" && p.Label != "APAAR ID" {
			t.Errorf("APAAR ID label = %q", p.Label)
		}
		n := strings.ToLower(p.Name)
		for _, banned := range []string{"phone", "mobile", "email", "aadhaar"} {
			if strings.Contains(n, banned) {
				t.Errorf("certificate placeholder %s carries contact or identity data (%s)", p.Name, banned)
			}
		}
	}
}

func TestRenderReplacesOnceAndNamesMissingValues(t *testing.T) {
	vals := map[string]string{"student.name": "Asha {{school.name}}", "school.name": "Demo School", "student.className": "  "}
	got, missing := Render("Dear {{ student.name }}, class {{student.className}} at {{school.name}}; {{student.apaarId}} {{student.apaarId}}", vals)
	// a value that looks like a placeholder is never expanded a second time
	if want := "Dear Asha {{school.name}}, class {{student.className}} at Demo School; {{student.apaarId}} {{student.apaarId}}"; got != want {
		t.Errorf("rendered = %q", got)
	}
	// blank and absent values are both missing, once each, in order of use
	if len(missing) != 2 || missing[0] != "student.className" || missing[1] != "student.apaarId" {
		t.Errorf("missing = %v", missing)
	}
	if Label(Certificate, "student.className") != "Class" || Label(Certificate, "nope") != "nope" {
		t.Errorf("label lookup wrong")
	}
}
