package rules

import (
	"testing"
	"time"

	"calendar-sync/pkg/models"
)

func TestPrivacyMasking(t *testing.T) {
	cases := []struct {
		input       string
		isPrivate   bool
		expectedSum string
	}{
		{"X Doctor appointment", true, "Privat"},
		{"x Secret meeting", true, "Privat"},
		{"X  Double space meeting", true, "Privat"},
		{"CF PT session", false, "CF PT session"},
		{"Family dinner", false, "Family dinner"},
		{"Xmas party", false, "Xmas party"}, // No space after X
	}

	for _, tc := range cases {
		ev := &models.Event{
			Summary:     tc.input,
			Description: "Confidential notes",
			Location:    "Secret clinic",
			Origin:      "google",
		}

		masked := ApplyPrivacyMask(ev)
		if masked != tc.isPrivate {
			t.Errorf("[%s] Expected masked=%v, got %v", tc.input, tc.isPrivate, masked)
		}

		if ev.Summary != tc.expectedSum {
			t.Errorf("[%s] Expected summary %s, got %s", tc.input, tc.expectedSum, ev.Summary)
		}

		if tc.isPrivate {
			if ev.Description != "" {
				t.Errorf("[%s] Expected description to be cleared, got '%s'", tc.input, ev.Description)
			}
			if ev.Location != "" {
				t.Errorf("[%s] Expected location to be cleared, got '%s'", tc.input, ev.Location)
			}
		}
	}
}

func TestCustodyRules(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Oslo")
	minDate := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)

	cases := []struct {
		summary     string
		isCustody   bool
		transp      string
		isImmutable bool
	}{
		{"Guttene til TK", true, "transparent", true},
		{"Guttene til LS ", true, "transparent", true},
		{"guttene til tk", true, "transparent", true},
		{"Erik gitar", false, "opaque", false},
		{"Fotballtrening G14", false, "opaque", false},
		{"Tante Marta 80-års lag", false, "opaque", false},
		{"Hanna bursdag", false, "opaque", false},
	}

	for _, tc := range cases {
		ev := &models.Event{
			Summary:   tc.summary,
			Origin:    "apple",
			IsAllDay:  true,
			StartDate: "2026-11-05",
			EndDate:   "2026-11-06",
		}
		shouldSync, transp, isImm, _ := ShouldSyncAppleToGoogle(ev, minDate, loc)
		if !shouldSync {
			t.Fatalf("Expected %s to sync to Google", tc.summary)
		}
		if transp != tc.transp {
			t.Errorf("[%s] Expected transparency %s, got %s", tc.summary, tc.transp, transp)
		}
		if isImm != tc.isImmutable {
			t.Errorf("[%s] Expected isImmutable %v, got %v", tc.summary, tc.isImmutable, isImm)
		}
	}
}

func TestGoogleToAppleRules(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Oslo")
	minDate := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)

	cases := []struct {
		summary    string
		shouldSync bool
	}{
		{"CrossFit Session", true},
		{"CF PT", true},
		{"X Doctor appointment", true},
		{"x Personal matter", true},
		{"Client project review", true},
		{"Dentist appointment", true},
	}

	for _, tc := range cases {
		ev := &models.Event{
			Summary:   tc.summary,
			Origin:    "google",
			IsAllDay:  true,
			StartDate: "2026-11-05",
			EndDate:   "2026-11-06",
		}
		shouldSync, transp, _ := ShouldSyncGoogleToApple(ev, minDate, loc)
		if shouldSync != tc.shouldSync {
			t.Errorf("[%s] Expected shouldSync %v, got %v", tc.summary, tc.shouldSync, shouldSync)
		}
		if shouldSync && transp != "opaque" {
			t.Errorf("[%s] Expected opaque transparency, got %s", tc.summary, transp)
		}
	}
}

func TestLoopPrevention(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Oslo")
	minDate := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)

	// Event from Apple should not sync back from Google to Apple
	appleOriginInGoogle := &models.Event{
		Summary:   "Fotballtrening G14",
		Origin:    "apple",
		IsAllDay:  true,
		StartDate: "2026-11-05",
	}
	shouldSync, _, _ := ShouldSyncGoogleToApple(appleOriginInGoogle, minDate, loc)
	if shouldSync {
		t.Errorf("Expected loop prevention to block apple-origin event from syncing back to apple")
	}

	// Event from Google should not sync back from Apple to Google
	googleOriginInApple := &models.Event{
		Summary:   "Privat",
		Origin:    "google",
		IsAllDay:  true,
		StartDate: "2026-11-05",
	}
	shouldSyncA, _, _, _ := ShouldSyncAppleToGoogle(googleOriginInApple, minDate, loc)
	if shouldSyncA {
		t.Errorf("Expected loop prevention to block google-origin event from syncing back to google")
	}
}

func TestPTMasking(t *testing.T) {
	cases := []struct {
		name        string
		summary     string
		description string
		location    string
		wantMask    bool
		wantSummary string
	}{
		{"PT exact", "PT", "Notes", "Gym", true, "Crossfit"},
		{"PT 55", "PT 55", "Notes", "Gym", true, "Crossfit"},
		{"PT 55 with trainer", "PT 55 - Thor Ingham and Aina Wie Haveland", "Booked", "Crossfit Bryggen", true, "Crossfit"},
		{"PT-timen", "Thor Ingham, PT-timen er i boks!", "Details", "Studio", true, "Crossfit"},
		{"Trainer in description", "Trening", "Session with Aina Wie Haveland", "Gym", true, "Crossfit"},
		{"Trainer in summary", "Økt med aina wie haveland", "", "Gym", true, "Crossfit"},
		{"Optiker negative", "Optiker", "Checkup", "Town", false, "Optiker"},
		{"Apotek negative", "Apotek", "Pickup", "Mall", false, "Apotek"},
		{"September negative", "September review", "Notes", "Office", false, "September review"},
		{"Crossfit negative", "Crossfit", "WOD", "Box", false, "Crossfit"},
		{"Family dinner negative", "Family dinner", "Home", "Home", false, "Family dinner"},
	}

	for _, tc := range cases {
		ev := &models.Event{
			Summary:     tc.summary,
			Description: tc.description,
			Location:    tc.location,
			Origin:      "google",
		}
		got := ApplyPTMask(ev)
		if got != tc.wantMask {
			t.Errorf("[%s] ApplyPTMask = %v, want %v", tc.name, got, tc.wantMask)
		}
		if ev.Summary != tc.wantSummary {
			t.Errorf("[%s] Summary = %q, want %q", tc.name, ev.Summary, tc.wantSummary)
		}
		if tc.wantMask {
			if ev.Description != "" {
				t.Errorf("[%s] Description = %q, want empty", tc.name, ev.Description)
			}
			if ev.Location != "" {
				t.Errorf("[%s] Location = %q, want empty", tc.name, ev.Location)
			}
		} else {
			if ev.Description != tc.description || ev.Location != tc.location {
				t.Errorf("[%s] Expected Description and Location to remain unchanged", tc.name)
			}
		}
	}
}
