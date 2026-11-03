package caldav

import (
	"testing"
)

func TestParseICSEvent(t *testing.T) {
	raw := `BEGIN:VCALENDAR
VERSION:2.0
CALSCALE:GREGORIAN
BEGIN:VEVENT
SUMMARY:Guttene til TK
DTSTART;VALUE=DATE:20241007
DTEND;VALUE=DATE:20241015
UID:280474F1-3CB6-4042-A0C3-4909662F8256
RRULE:FREQ=WEEKLY;INTERVAL=2
END:VEVENT
END:VCALENDAR`

	ev, err := ParseICSEvent(raw)
	if err != nil {
		t.Fatalf("Failed to parse event: %v", err)
	}

	if ev.Summary != "Guttene til TK" {
		t.Errorf("Expected summary 'Guttene til TK', got %s", ev.Summary)
	}
	if !ev.IsAllDay {
		t.Errorf("Expected IsAllDay to be true")
	}
	if ev.StartDate != "2024-10-07" {
		t.Errorf("Expected StartDate 2024-10-07, got %s", ev.StartDate)
	}
	if ev.EndDate != "2024-10-15" {
		t.Errorf("Expected EndDate 2024-10-15, got %s", ev.EndDate)
	}
	if len(ev.Recurrence) != 1 || ev.Recurrence[0] != "FREQ=WEEKLY;INTERVAL=2" {
		t.Errorf("Expected RRULE 'FREQ=WEEKLY;INTERVAL=2', got %v", ev.Recurrence)
	}
}

func TestUnfoldICS(t *testing.T) {
	folded := "RELATED-TO;RELTYPE=X-CALENDARSERVER-RECURRENCE-SET:96E15319-05E4-411E-891\r\n 1-2DD1E70BFC03\r\nSUMMARY:Test"
	unfolded := UnfoldICS(folded)

	expected := "RELATED-TO;RELTYPE=X-CALENDARSERVER-RECURRENCE-SET:96E15319-05E4-411E-8911-2DD1E70BFC03\nSUMMARY:Test"
	if unfolded != expected {
		t.Errorf("Expected unfolded string:\n%s\nGot:\n%s", expected, unfolded)
	}
}
