package models

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
)

// Event is our unified calendar event model
type Event struct {
	UID           string
	Origin        string // "apple" or "google"
	Summary       string
	Description   string
	Location      string
	IsAllDay      bool
	StartDate     string    // YYYY-MM-DD
	EndDate       string    // YYYY-MM-DD
	StartDateTime time.Time // UTC or local with offset
	EndDateTime   time.Time
	TimeZone      string // e.g. "Europe/Oslo"
	Recurrence    []string
	Transparency  string // "transparent" (Free) or "opaque" (Busy)
	AppleHref     string
	AppleETag     string
	GoogleID      string
	GoogleETag    string
	ETag          string
	LastModified  time.Time
	IsImmutable   bool   // If true, must NEVER be modified/deleted in source (kid custody)
	AppleCalendar string // "family" (Hjemme) or "private" (Privat iCloud)
}

// Clone creates a shallow copy with a duplicated recurrence slice
func (e *Event) Clone() *Event {
	c := *e
	if len(e.Recurrence) > 0 {
		c.Recurrence = make([]string, len(e.Recurrence))
		copy(c.Recurrence, e.Recurrence)
	}
	return &c
}

// TimeHash generates a hash based purely on the event's timing (start/end/allday/recurrence)
func (e *Event) TimeHash() string {
	var sb strings.Builder
	if e.IsAllDay {
		sb.WriteString(fmt.Sprintf("allday:%s-%s", e.StartDate, e.EndDate))
	} else {
		sb.WriteString(fmt.Sprintf("time:%d-%d", e.StartDateTime.Unix(), e.EndDateTime.Unix()))
	}
	sb.WriteString("|")
	for _, r := range e.Recurrence {
		norm := strings.TrimSpace(r)
		if strings.HasPrefix(strings.ToUpper(norm), "RRULE:") {
			norm = norm[6:]
		}
		sb.WriteString(norm)
		sb.WriteString(";")
	}
	h := sha256.Sum256([]byte(sb.String()))
	return fmt.Sprintf("%x", h)
}

// ComputeHash generates a deterministic SHA-256 hash representing all event contents
func (e *Event) ComputeHash() string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(e.Summary))
	sb.WriteString("|")
	sb.WriteString(strings.TrimSpace(e.Description))
	sb.WriteString("|")
	sb.WriteString(strings.TrimSpace(e.Location))
	sb.WriteString("|")
	transp := strings.ToLower(e.Transparency)
	if transp == "" {
		transp = "opaque"
	}
	sb.WriteString(transp)
	sb.WriteString("|")
	sb.WriteString(e.TimeHash())

	h := sha256.Sum256([]byte(sb.String()))
	return fmt.Sprintf("%x", h)
}

// DisplayTime returns a human-readable start/end time representation
func (e *Event) DisplayTime() string {
	if e.IsAllDay {
		if e.EndDate != "" && e.EndDate != e.StartDate {
			return fmt.Sprintf("%s -> %s (All Day)", e.StartDate, e.EndDate)
		}
		return fmt.Sprintf("%s (All Day)", e.StartDate)
	}
	loc, err := time.LoadLocation(e.TimeZone)
	if err != nil || e.TimeZone == "" {
		loc = time.Local
	}
	st := e.StartDateTime.In(loc).Format("2006-01-02 15:04")
	et := e.EndDateTime.In(loc).Format("15:04")
	return fmt.Sprintf("%s - %s", st, et)
}
