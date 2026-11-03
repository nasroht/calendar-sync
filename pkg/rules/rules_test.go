package rules

import (
	"testing"

	"calendar-sync/pkg/models"
)

func TestCustodyRules(t *testing.T) {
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
			Summary: tc.summary,
			Origin:  "apple",
		}
		shouldSync, transp, isImm := ShouldSyncAppleToGoogle(ev)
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
			Summary: tc.summary,
			Origin:  "google",
		}
		shouldSync, transp := ShouldSyncGoogleToApple(ev)
		if shouldSync != tc.shouldSync {
			t.Errorf("[%s] Expected shouldSync %v, got %v", tc.summary, tc.shouldSync, shouldSync)
		}
		if shouldSync && transp != "opaque" {
			t.Errorf("[%s] Expected opaque transparency, got %s", tc.summary, transp)
		}
	}
}

func TestLoopPrevention(t *testing.T) {
	// Event from Apple should not sync back from Google to Apple
	appleOriginInGoogle := &models.Event{
		Summary: "Fotballtrening G14",
		Origin:  "apple",
	}
	shouldSync, _ := ShouldSyncGoogleToApple(appleOriginInGoogle)
	if shouldSync {
		t.Errorf("Expected loop prevention to block apple-origin event from syncing back to apple")
	}

	// Event from Google should not sync back from Apple to Google
	googleOriginInApple := &models.Event{
		Summary: "CF",
		Origin:  "google",
	}
	shouldSyncA, _, _ := ShouldSyncAppleToGoogle(googleOriginInApple)
	if shouldSyncA {
		t.Errorf("Expected loop prevention to block google-origin event from syncing back to google")
	}
}
