package report

// Status is what a finding is: passed, failed, skipped or a note.
type Status string

const (
	Passed  Status = "ok"
	Failed  Status = "fail"
	Skipped Status = "skip"
	Noted   Status = "note"
)

// Finding is one thing a check found, as a value: a check says what it
// found, and a Frontend how it looks (Show). Text is a line a person reads.
type Finding struct {
	Status Status
	Text   string
}

// OK is a finding that passed.
func OK(text string) Finding { return Finding{Passed, text} }

// Fail is a finding that failed.
func Fail(text string) Finding { return Finding{Failed, text} }

// Skip is a finding of something not checked, or not there to check.
func Skip(text string) Finding { return Finding{Skipped, text} }

// Note is a finding that only informs.
func Note(text string) Finding { return Finding{Noted, text} }

// Show puts the findings on f, a line each, in order.
func Show(f Frontend, findings ...Finding) {
	for _, it := range findings {
		switch it.Status {
		case Passed:
			f.OK(it.Text)
		case Failed:
			f.Fail(it.Text)
		case Skipped:
			f.Skip(it.Text)
		default:
			f.Note(it.Text)
		}
	}
}

// Failures counts the findings that failed.
func Failures(findings []Finding) int {
	n := 0
	for _, it := range findings {
		if it.Status == Failed {
			n++
		}
	}
	return n
}
