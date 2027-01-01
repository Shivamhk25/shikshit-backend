package authpolicy

import "testing"

func TestGoogleEmailAllowed(t *testing.T) {
	p := Defaults()
	p.GoogleDomains = []string{"school.edu.in"}
	if p.GoogleEmailAllowed("a@school.edu.in") {
		t.Fatal("Google is off: nobody may sign in with it")
	}
	p.GoogleLogin = true
	for email, want := range map[string]bool{
		"a@school.edu.in": true, "A@SCHOOL.EDU.IN": true, "a@evil.com": false, "a@x.school.edu.in": false,
		"a@school.edu.in.evil.com": false, "school.edu.in": false, "@school.edu.in": false, "a@": false,
	} {
		if got := p.GoogleEmailAllowed(email); got != want {
			t.Errorf("%q = %v, want %v", email, got, want)
		}
	}
	p.GoogleDomains = nil
	if p.GoogleEmailAllowed("a@school.edu.in") {
		t.Fatal("an empty allow-list must allow no one")
	}
}
