package rules

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"calendar-sync/pkg/models"
)

const PTMaskedSummary = "Crossfit"

var ptSummaryRegex = regexp.MustCompile(`(?i)\bpt\b`)

// IsPTEvent reports whether an event represents a personal training session
// matching standalone "PT" in the summary (e.g. "PT", "PT 55", "PT-timen")
// or trainer "Aina Wie Haveland" in the summary or description.
func IsPTEvent(ev *models.Event) bool {
	if ev == nil {
		return false
	}
	if ptSummaryRegex.MatchString(ev.Summary) {
		return true
	}
	if strings.Contains(strings.ToLower(ev.Summary), "aina wie haveland") {
		return true
	}
	return strings.Contains(strings.ToLower(ev.Description), "aina wie haveland")
}

// ApplyPTMask masks a PT event's summary to "Crossfit" and clears description & location.
// Returns true if PT masking was applied.
func ApplyPTMask(ev *models.Event) bool {
	if !IsPTEvent(ev) {
		return false
	}
	ev.Summary = PTMaskedSummary
	ev.Description = ""
	ev.Location = ""
	return true
}

// IsCustodySchedule checks if an event corresponds to the kid custody rotation
// Matches: "Guttene til TK", "Guttene til LS"
func IsCustodySchedule(summary string) bool {
	norm := strings.ToLower(strings.TrimSpace(summary))
	return strings.Contains(norm, "guttene til tk") || strings.Contains(norm, "guttene til ls")
}

// IsPrivatePrefix checks if an event summary begins with "X " or "x "
func IsPrivatePrefix(summary string) bool {
	s := strings.TrimSpace(summary)
	return strings.HasPrefix(s, "X ") || strings.HasPrefix(s, "x ")
}

// ApplyPrivacyMask masks the event summary to "Privat" and clears description & location
// if the event summary is prefixed with "X " or "x ".
// Returns true if privacy masking was applied.
func ApplyPrivacyMask(ev *models.Event) bool {
	if !IsPrivatePrefix(ev.Summary) {
		return false
	}
	ev.Summary = "Privat"
	ev.Description = ""
	ev.Location = ""
	return true
}

// NormalizeToWindow ensures events start within or on the sync window (>= minDate).
// If an event is recurring and its start is before minDate, it advances the start date
// to the first recurrence occurrence on or after minDate so historical past events are not created.
// Returns false if the event ended or expired before minDate.
func NormalizeToWindow(ev *models.Event, minDate time.Time, loc *time.Location) bool {
	minDateStr := minDate.Format("2006-01-02")

	// 1. Non-recurring event
	if len(ev.Recurrence) == 0 {
		if ev.IsAllDay {
			end := ev.EndDate
			if end == "" {
				end = ev.StartDate
			}
			return end >= minDateStr
		}
		end := ev.EndDateTime
		if end.IsZero() {
			end = ev.StartDateTime
		}
		return !end.Before(minDate)
	}

	// 2. Recurring event: parse RRULE and advance start if before minDate
	rrule := strings.TrimSpace(ev.Recurrence[0])
	if strings.HasPrefix(strings.ToUpper(rrule), "RRULE:") {
		rrule = rrule[6:]
	}
	freq := ""
	interval := 1
	var untilTime time.Time

	parts := strings.Split(rrule, ";")
	for _, p := range parts {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToUpper(strings.TrimSpace(kv[0]))
		v := strings.ToUpper(strings.TrimSpace(kv[1]))
		switch k {
		case "FREQ":
			freq = v
		case "INTERVAL":
			if iv, err := strconv.Atoi(v); err == nil && iv > 0 {
				interval = iv
			}
		case "UNTIL":
			if len(v) == 8 {
				untilTime, _ = time.ParseInLocation("20060102", v, loc)
			} else {
				untilTime, _ = time.Parse("20060102T150405Z", v)
			}
		}
	}

	if ev.IsAllDay {
		st, err := time.ParseInLocation("2006-01-02", ev.StartDate, loc)
		if err != nil {
			return true
		}
		et := st
		if ev.EndDate != "" {
			if t, err := time.ParseInLocation("2006-01-02", ev.EndDate, loc); err == nil {
				et = t
			}
		}
		duration := et.Sub(st)

		for st.Before(minDate) {
			switch freq {
			case "WEEKLY":
				st = st.AddDate(0, 0, 7*interval)
			case "DAILY":
				st = st.AddDate(0, 0, interval)
			case "MONTHLY":
				st = st.AddDate(0, interval, 0)
			case "YEARLY":
				st = st.AddDate(interval, 0, 0)
			default:
				return true
			}
		}

		if !untilTime.IsZero() && st.After(untilTime) {
			return false // recurrence ended before minDate
		}

		ev.StartDate = st.Format("2006-01-02")
		ev.EndDate = st.Add(duration).Format("2006-01-02")
		return true
	} else {
		duration := ev.EndDateTime.Sub(ev.StartDateTime)
		st := ev.StartDateTime.In(loc)

		for st.Before(minDate) {
			switch freq {
			case "WEEKLY":
				st = st.AddDate(0, 0, 7*interval)
			case "DAILY":
				st = st.AddDate(0, 0, interval)
			case "MONTHLY":
				st = st.AddDate(0, interval, 0)
			case "YEARLY":
				st = st.AddDate(interval, 0, 0)
			default:
				return true
			}
		}

		if !untilTime.IsZero() && st.After(untilTime) {
			return false // recurrence ended before minDate
		}

		ev.StartDateTime = st
		ev.EndDateTime = st.Add(duration)
		return true
	}
}

// ShouldSyncAppleToGoogle determines if an Apple event should be propagated to Google Calendar
// Returns: shouldSync, targetTransparency, isImmutable, reason
func ShouldSyncAppleToGoogle(ev *models.Event, minDate time.Time, loc *time.Location) (bool, string, bool, string) {
	summaryNorm := strings.ToLower(strings.TrimSpace(ev.Summary))

	if summaryNorm == "" {
		return false, "", false, "Empty summary"
	}

	// Never sync back events that originated from Google
	if ev.Origin == "google" {
		return false, "", false, "Loop prevention: originated from Google"
	}

	// Ensure event falls into sync window (>= minDate) and advance recurrence if needed
	if !NormalizeToWindow(ev, minDate, loc) {
		return false, "", false, "Event ended or expired prior to November 2026"
	}

	// Rule 1: Kid Custody Schedule
	if IsCustodySchedule(ev.Summary) {
		// Synced to Google as transparent (Available/Free)
		// Marked as immutable (must never be deleted/modified in Apple)
		return true, "transparent", true, "Kid custody schedule (transparent / available)"
	}

	// Privacy Masking (if prefixed with X or x)
	if IsPrivatePrefix(ev.Summary) {
		ApplyPrivacyMask(ev)
		return true, "opaque", false, "Private event (masked to Privat)"
	}

	// Default for all other family commitments in Hjemme:
	// Synced to Google as opaque (Busy) so scheduling tools see Thor is unavailable
	return true, "opaque", false, "Family commitment (busy block)"
}

// ShouldSyncGoogleToApple determines if a Google Calendar event should be propagated to Apple Hjemme
// All user appointments from Google sync to Apple Hjemme unless they originated from Apple.
// Returns: shouldSync, targetTransparency, reason
func ShouldSyncGoogleToApple(ev *models.Event, minDate time.Time, loc *time.Location) (bool, string, string) {
	summaryNorm := strings.ToLower(strings.TrimSpace(ev.Summary))
	if summaryNorm == "" {
		return false, "", "Empty summary"
	}

	// Never sync back events that originated from Apple
	if ev.Origin == "apple" {
		return false, "", "Loop prevention: originated from Apple"
	}

	// Check window
	if !NormalizeToWindow(ev, minDate, loc) {
		return false, "", "Event ended prior to sync window"
	}

	// All other Google user events sync to Apple Hjemme as busy timed blocks
	return true, "opaque", "Google calendar event"
}
