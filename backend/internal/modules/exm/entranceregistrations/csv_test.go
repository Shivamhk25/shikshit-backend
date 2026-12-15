package entranceregistrations

import (
	"strings"
	"testing"
)

// TestWriteCSVQuotesAndNeutralisesFormulas: RFC 4180 quoting for commas, quotes and line breaks, and a single quote
// before any cell that starts with =, +, -, @, a tab or a carriage return.
func TestWriteCSVQuotesAndNeutralisesFormulas(t *testing.T) {
	var b strings.Builder
	err := WriteCSV(&b, []Registration{
		{EntranceExamCode: "EEX-000001", EntranceExamTitle: "=1+1", ExamDate: "2027-01-16", RollNumber: 7, ApplicationNumber: "REG-000045",
			ApplicantName: `Ravi, "RK" Rao`, ClassName: "\tTab", Status: "registered"},
		{EntranceExamCode: "+x", EntranceExamTitle: "-x", ExamDate: "@x", RollNumber: 1, ApplicationNumber: "\rx", ApplicantName: "line\nbreak", ClassName: "a=b", Status: "withdrawn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "Exam code,Exam title,Exam date,Roll number,Application number,Applicant name,Class,Status\n" +
		"EEX-000001,'=1+1,2027-01-16,7,REG-000045,\"Ravi, \"\"RK\"\" Rao\",'\tTab,registered\n" +
		"'+x,'-x,'@x,1,\"'\rx\",\"line\nbreak\",a=b,withdrawn\n"
	if b.String() != want {
		t.Errorf("csv =\n%q\nwant\n%q", b.String(), want)
	}
}
