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
