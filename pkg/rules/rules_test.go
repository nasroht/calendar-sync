package rules

import (
	"testing"
	"time"

	"calendar-sync/pkg/models"
)

func TestBirthdayFilter(t *testing.T) {
	birthdays := []string{
		"Hanna bursdag",
		"Christina bøhmer bursdag",
		"TK bursdag",
		"Tante Marta 80-års lag",
		"Ole 50 år",
		"John birthday",
		"Kari fødselsdag",
		"B-day party",
	}

	for _, b := range birthdays {
		if !IsBirthday(b) {
			t.Errorf("Expected IsBirthday('%s') to be true", b)
		}

		ev := &models.Event{
			Summary: b,
			Origin:  "apple",
		}
		loc, _ := time.LoadLocation("Europe/Oslo")
		minDate := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
		shouldSync, _, _, reason := ShouldSyncAppleToGoogle(ev, minDate, loc)
		if shouldSync {
			t.Errorf("Expected birthday '%s' to be excluded from sync, reason: %s", b, reason)
		}
	}

	nonBirthdays := []string{
		"Guttene til TK",
		"Guttene til LS",
		"Erik gitar",
		"CF",
		"Fotballtrening G14",
		"Levere bil til EU-kontroll",
	}

	for _, nb := range nonBirthdays {
		if IsBirthday(nb) {
			t.Errorf("Expected IsBirthday('%s') to be false", nb)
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

func TestCrossFitRules(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Oslo")
	minDate := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)

	cases := []struct {
		summary    string
		shouldSync bool
	}{
		{"CrossFit Session", true},
		{"CF PT", true},
		{"CF", true},
		{"PT time", true},
		{"Personlig trener", true},
		{"Dentist appointment", false},
		{"Work meeting", false},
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
		Summary:   "CF",
		Origin:    "google",
		IsAllDay:  true,
		StartDate: "2026-11-05",
	}
	shouldSyncA, _, _, _ := ShouldSyncAppleToGoogle(googleOriginInApple, minDate, loc)
	if shouldSyncA {
		t.Errorf("Expected loop prevention to block google-origin event from syncing back to google")
	}
}
