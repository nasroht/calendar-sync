package rules

import (
	"strings"

	"calendar-sync/pkg/models"
)

// IsCustodySchedule checks if an event corresponds to the kid custody rotation
// Matches: "Guttene til TK", "Guttene til LS"
func IsCustodySchedule(summary string) bool {
	norm := strings.ToLower(strings.TrimSpace(summary))
	return strings.Contains(norm, "guttene til tk") || strings.Contains(norm, "guttene til ls")
}

// IsCrossFitOrPT checks if a Google event is a CrossFit or Personal Trainer booking
func IsCrossFitOrPT(summary string) bool {
	norm := strings.ToLower(strings.TrimSpace(summary))
	if norm == "" {
		return false
	}

	keywords := []string{
		"crossfit",
		"cross fit",
		"cf ",
		" cf",
		"pt ",
		" pt",
		"personlig trener",
		"trening med",
	}

	// Exact matches or substring checks with word boundary logic
	if norm == "cf" || norm == "pt" {
		return true
	}

	for _, kw := range keywords {
		if strings.Contains(norm, kw) {
			return true
		}
	}
	return false
}

// ShouldSyncAppleToGoogle determines if an Apple event should be propagated to Google Calendar
// Returns: shouldSync, targetTransparency, isImmutable
func ShouldSyncAppleToGoogle(ev *models.Event) (bool, string, bool) {
	summaryNorm := strings.ToLower(strings.TrimSpace(ev.Summary))

	// Skip empty summaries or noise
	if summaryNorm == "" {
		return false, "", false
	}

	// Never sync back events that originated from Google
	if ev.Origin == "google" {
		return false, "", false
	}

	// Filter out birthdays or standard holiday markers
	if strings.Contains(summaryNorm, "bursdag") || strings.Contains(summaryNorm, "birthday") {
		return false, "", false
	}

	// Rule 1: Kid Custody Schedule
	if IsCustodySchedule(ev.Summary) {
		// Synced to Google as transparent (Available/Free)
		// Marked as immutable (must never be deleted/modified in Apple)
		return true, "transparent", true
	}

	// Default for all other family commitments in Hjemme:
	// Synced to Google as opaque (Busy) so scheduling tools see Thor is unavailable
	return true, "opaque", false
}

// ShouldSyncGoogleToApple determines if a Google Calendar event should be propagated to Apple Hjemme
// Returns: shouldSync, targetTransparency
func ShouldSyncGoogleToApple(ev *models.Event) (bool, string) {
	summaryNorm := strings.ToLower(strings.TrimSpace(ev.Summary))
	if summaryNorm == "" {
		return false, ""
	}

	// Never sync back events that originated from Apple
	if ev.Origin == "apple" {
		return false, ""
	}

	// Rule 2: CrossFit / PT Appointments
	if IsCrossFitOrPT(ev.Summary) {
		// Synced to Apple Hjemme as opaque (Busy) timed block
		return true, "opaque"
	}

	// We only sync CrossFit/PT bookings from Google to Hjemme by default
	return false, ""
}
