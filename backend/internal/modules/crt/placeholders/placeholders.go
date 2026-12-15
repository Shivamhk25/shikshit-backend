// Package placeholders checks the {{name}} placeholders in template text (CRT-03 certificate templates, CRT-05 print
// templates) and lists the ones each kind of template supports.
//
// Template text is plain text. A placeholder is a name in double braces, such as {{student.name}}; spaces inside the
// braces are allowed. There is no other markup: a blank line starts a new paragraph, and anything that looks like an
// HTML tag is refused, so a template can never carry markup into a page or a PDF.
package placeholders

import (
	"regexp"
	"strings"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Placeholder is one name a template may use, with a label and an example value for the editor.
type Placeholder struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Example string `json:"example"`
}

// Certificate lists what a certificate body may use: the student, the school and the certificate itself. The APAAR ID
// is the one identity number allowed (founder answer A-37, recorded in shikshit-company PR #34, chore/approvals-exm-asg-trn); contact details (phones, emails) are deliberately absent.
var Certificate = []Placeholder{
	{"student.name", "Student's full name", "Aarav Sharma"},
	{"student.firstName", "Student's first name", "Aarav"},
	{"student.registrationCode", "Registration code", "REG-2024-0117"},
	{"student.apaarId", "APAAR ID", "123456789012"},
	{"student.dateOfBirth", "Date of birth", "14 Mar 2014"},
	{"student.gender", "Gender", "Male"},
	{"student.admissionDate", "Date of admission", "01 Apr 2020"},
	{"student.className", "Class", "Class 6"},
	{"student.sectionName", "Section", "A"},
	{"student.rollNumber", "Roll number", "17"},
	{"guardian.names", "Parents or guardians", "Ramesh Sharma (Father), Sunita Sharma (Mother)"},
	{"year.name", "Academic year", "2026-27"},
	{"school.name", "School name", "Demo Public School"},
	{"certificate.number", "Certificate number", "CRT-000012"},
	{"certificate.issuedOn", "Date of issue", "02 Dec 2026"},
}

// Document kinds the product prints today, and the tokens each one has a value for.
const (
	FeeReceipt          = "fee_receipt"
	TransferCertificate = "transfer_certificate"
)

// Kinds lists the document kinds in display order.
var Kinds = []string{FeeReceipt, TransferCertificate}

// Tokens maps each document kind to what its notes may use. They are the values the receipt and the transfer
// certificate PDFs already print.
var Tokens = map[string][]Placeholder{
	FeeReceipt: {
		{"school.name", "School name", "Demo Public School"},
		{"receipt.number", "Receipt number", "RCT-000245"},
		{"receipt.paidOn", "Date paid", "02 Dec 2026"},
		{"receipt.total", "Total paid", "₹12,500.00"},
		{"receipt.method", "Paid by", "UPI"},
		{"receipt.reference", "Payment reference", "UTR 402911837261"},
		{"student.name", "Student's full name", "Aarav Sharma"},
		{"student.registrationCode", "Registration code", "REG-2024-0117"},
		{"student.className", "Class and section", "Class 6 A"},
		{"fee.scheduleName", "Fee schedule", "Term 1"},
		{"year.name", "Academic year", "2026-27"},
	},
	TransferCertificate: {
		{"school.name", "School name", "Demo Public School"},
		{"certificate.number", "Certificate number", "TC-000031"},
		{"certificate.issuedOn", "Date of issue", "02 Dec 2026"},
		{"student.name", "Student's full name", "Aarav Sharma"},
		{"student.registrationCode", "Registration code", "REG-2024-0117"},
		{"student.dateOfBirth", "Date of birth", "14 Mar 2014"},
		{"student.gender", "Gender", "Male"},
		{"student.admissionDate", "Date of admission", "01 Apr 2020"},
		{"student.className", "Class last studied", "Class 6 - A"},
		{"guardian.names", "Parents or guardians", "Ramesh Sharma (Father), Sunita Sharma (Mother)"},
		{"year.name", "Academic year", "2026-27"},
		{"transfer.lastAttendanceDate", "Last day of attendance", "30 Nov 2026"},
		{"transfer.reason", "Reason for leaving", "Family moving to another city"},
		{"transfer.destinationSchool", "School the student moves to", "Green Valley School, Pune"},
	},
}

var (
	placeholderRE = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	// a tag opener: "<b", "</p", "<!--", "<?xml". A lone "<" before a digit or a space ("age < 5") is ordinary text.
	tagRE = regexp.MustCompile(`<\s*/?\s*[A-Za-z!?]`)
)

// Used returns the placeholder names text uses, in order of first use, trimmed of spaces.
func Used(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range placeholderRE.FindAllStringSubmatch(text, -1) {
		n := strings.TrimSpace(m[1])
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// Check adds a field error for text that has an HTML tag, a brace pair that is not closed, or a placeholder not in
// allowed. The message names the unknown placeholders, so the editor can point at them.
func Check(errs *crud.FieldErrors, field, text string, allowed []Placeholder) {
	if tagRE.MatchString(text) {
		errs.Add(field, "markup_not_allowed", "Use plain text: HTML tags are not allowed. A blank line starts a new paragraph.")
		return
	}
	rest := placeholderRE.ReplaceAllString(text, "")
	if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		errs.Add(field, "unclosed_placeholder", "Write each placeholder as {{name}}, with two braces on each side.")
		return
	}
	known := make(map[string]bool, len(allowed))
	for _, p := range allowed {
		known[p.Name] = true
	}
	var unknown []string
	for _, n := range Used(text) {
		if !known[n] {
			unknown = append(unknown, "{{"+n+"}}")
		}
	}
	if len(unknown) > 0 {
		errs.Add(field, "unknown_placeholder", "Unknown placeholder: "+strings.Join(unknown, ", ")+". Choose one from the list.")
	}
}

// Render replaces each {{name}} in text with values[name], in one pass: a value that itself holds "{{...}}" is never
// expanded again. It returns the names that were used but have no value (missing or blank), in order of first use,
// and leaves those placeholders in place. Text is expected to have passed Check.
func Render(text string, values map[string]string) (string, []string) {
	var missing []string
	seen := map[string]bool{}
	out := placeholderRE.ReplaceAllStringFunc(text, func(m string) string {
		name := strings.TrimSpace(m[2 : len(m)-2])
		if v := strings.TrimSpace(values[name]); v != "" {
			return v
		}
		if !seen[name] {
			seen[name] = true
			missing = append(missing, name)
		}
		return m
	})
	return out, missing
}

// Label returns the label of a placeholder in list, or its name when it is not listed.
func Label(list []Placeholder, name string) string {
	for _, p := range list {
		if p.Name == name {
			return p.Label
		}
	}
	return name
}
