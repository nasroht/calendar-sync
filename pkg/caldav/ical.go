package caldav

import (
	"bufio"
	"fmt"
	"strings"
	"time"

	"calendar-sync/pkg/models"
)

// UnfoldICS unescapes folded lines according to RFC 5545 (lines beginning with space or tab)
func UnfoldICS(raw string) string {
	var sb strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := scanner.Text()
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			sb.WriteString(line[1:])
		} else {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(line)
		}
	}
	return sb.String()
}

// ParseICSEvent parses a single VEVENT block from an iCalendar string
func ParseICSEvent(rawICS string) (*models.Event, error) {
	unfolded := UnfoldICS(rawICS)
	scanner := bufio.NewScanner(strings.NewReader(unfolded))

	ev := &models.Event{
		Origin:       "apple",
		Transparency: "opaque",
		TimeZone:     "Europe/Oslo",
	}

	inVEvent := false
	var rrules []string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "BEGIN:VEVENT" {
			inVEvent = true
			continue
		}
		if line == "END:VEVENT" {
			inVEvent = false
			continue
		}
		if !inVEvent {
			continue
		}

		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}

		propHeader := parts[0]
		val := parts[1]

		propParts := strings.Split(propHeader, ";")
		propName := strings.ToUpper(strings.TrimSpace(propParts[0]))

		// Extract params like TZID or VALUE=DATE
		params := make(map[string]string)
		for _, p := range propParts[1:] {
			sub := strings.SplitN(p, "=", 2)
			if len(sub) == 2 {
				params[strings.ToUpper(strings.TrimSpace(sub[0]))] = strings.Trim(strings.TrimSpace(sub[1]), `"`)
			}
		}

		switch propName {
		case "UID":
			ev.UID = strings.TrimSpace(val)
		case "SUMMARY":
			ev.Summary = unescapeICS(val)
		case "DESCRIPTION":
			ev.Description = unescapeICS(val)
		case "LOCATION":
			ev.Location = unescapeICS(val)
		case "TRANSP":
			if strings.EqualFold(val, "TRANSPARENT") {
				ev.Transparency = "transparent"
			} else {
				ev.Transparency = "opaque"
			}
		case "RRULE":
			rrules = append(rrules, strings.TrimSpace(val))
		case "X-CALSYNC-ORIGIN":
			ev.Origin = strings.ToLower(strings.TrimSpace(val))
		case "X-CALSYNC-GOOGLE-ID":
			ev.GoogleID = strings.TrimSpace(val)
		case "LAST-MODIFIED":
			val = strings.TrimSpace(val)
			if t, err := time.Parse("20060102T150405Z", val); err == nil {
				ev.LastModified = t
			} else if t, err := time.Parse("20060102T150405", val); err == nil {
				ev.LastModified = t
			}
		case "DTSTART":
			isAllDay, dStr, dt, tz := parseICSTime(val, params)
			ev.IsAllDay = isAllDay
			if isAllDay {
				ev.StartDate = dStr
			} else {
				ev.StartDateTime = dt
				if tz != "" {
					ev.TimeZone = tz
				}
			}
		case "DTEND":
			isAllDay, dStr, dt, _ := parseICSTime(val, params)
			if isAllDay {
				ev.EndDate = dStr
			} else {
				ev.EndDateTime = dt
			}
		}
	}

	ev.Recurrence = rrules

	if ev.UID == "" {
		return nil, fmt.Errorf("event has no UID")
	}

	// Default end date/time if missing
	if ev.IsAllDay && ev.EndDate == "" {
		ev.EndDate = ev.StartDate
	} else if !ev.IsAllDay && ev.EndDateTime.IsZero() && !ev.StartDateTime.IsZero() {
		ev.EndDateTime = ev.StartDateTime.Add(1 * time.Hour)
	}

	return ev, nil
}

func parseICSTime(val string, params map[string]string) (bool, string, time.Time, string) {
	val = strings.TrimSpace(val)

	// Check if all-day (VALUE=DATE) or 8-digit YYYYMMDD string
	if params["VALUE"] == "DATE" || len(val) == 8 {
		if t, err := time.Parse("20060102", val); err == nil {
			return true, t.Format("2006-01-02"), time.Time{}, ""
		}
	}

	tzName := params["TZID"]
	if tzName == "" {
		tzName = "Europe/Oslo"
	}

	loc, err := time.LoadLocation(tzName)
	if err != nil {
		loc = time.UTC
	}

	// UTC format (ends with Z): 20060102T150405Z
	if strings.HasSuffix(val, "Z") {
		if t, err := time.Parse("20060102T150405Z", val); err == nil {
			return false, "", t, "UTC"
		}
	}

	// Local format with TZID: 20060102T150405
	if t, err := time.ParseInLocation("20060102T150405", val, loc); err == nil {
		return false, "", t, tzName
	}

	return false, "", time.Time{}, ""
}

func unescapeICS(s string) string {
	s = strings.ReplaceAll(s, `\\`, `\`)
	s = strings.ReplaceAll(s, `\,`, `,`)
	s = strings.ReplaceAll(s, `\;`, `;`)
	s = strings.ReplaceAll(s, `\N`, "\n")
	s = strings.ReplaceAll(s, `\n`, "\n")
	return s
}

func escapeICS(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `;`, `\;`)
	s = strings.ReplaceAll(s, `,`, `\,`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

// GenerateICS builds a RFC 5545 VCALENDAR document from an Event
func GenerateICS(ev *models.Event) string {
	var sb strings.Builder
	nowUTC := time.Now().UTC().Format("20060102T150405Z")

	sb.WriteString("BEGIN:VCALENDAR\r\n")
	sb.WriteString("VERSION:2.0\r\n")
	sb.WriteString("PRODID:-//calendar-sync//EN\r\n")
	sb.WriteString("CALSCALE:GREGORIAN\r\n")
	sb.WriteString("BEGIN:VEVENT\r\n")

	sb.WriteString(fmt.Sprintf("UID:%s\r\n", ev.UID))
	sb.WriteString(fmt.Sprintf("DTSTAMP:%s\r\n", nowUTC))
	sb.WriteString(fmt.Sprintf("SUMMARY:%s\r\n", escapeICS(ev.Summary)))

	if ev.Description != "" {
		sb.WriteString(fmt.Sprintf("DESCRIPTION:%s\r\n", escapeICS(ev.Description)))
	}
	if ev.Location != "" {
		sb.WriteString(fmt.Sprintf("LOCATION:%s\r\n", escapeICS(ev.Location)))
	}

	if ev.IsAllDay {
		sb.WriteString(fmt.Sprintf("DTSTART;VALUE=DATE:%s\r\n", strings.ReplaceAll(ev.StartDate, "-", "")))
		if ev.EndDate != "" {
			sb.WriteString(fmt.Sprintf("DTEND;VALUE=DATE:%s\r\n", strings.ReplaceAll(ev.EndDate, "-", "")))
		}
	} else {
		tz := ev.TimeZone
		if tz == "" {
			tz = "Europe/Oslo"
		}
		loc, err := time.LoadLocation(tz)
		if err != nil {
			loc = time.UTC
		}
		st := ev.StartDateTime.In(loc).Format("20060102T150405")
		et := ev.EndDateTime.In(loc).Format("20060102T150405")
		sb.WriteString(fmt.Sprintf("DTSTART;TZID=%s:%s\r\n", tz, st))
		sb.WriteString(fmt.Sprintf("DTEND;TZID=%s:%s\r\n", tz, et))
	}

	if ev.Transparency == "transparent" {
		sb.WriteString("TRANSP:TRANSPARENT\r\n")
	} else {
		sb.WriteString("TRANSP:OPAQUE\r\n")
	}

	for _, r := range ev.Recurrence {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(r), "RRULE:") {
			sb.WriteString(fmt.Sprintf("%s\r\n", r))
		} else {
			sb.WriteString(fmt.Sprintf("RRULE:%s\r\n", r))
		}
	}

	// Origin tracking
	sb.WriteString("X-CALSYNC-ORIGIN:google\r\n")
	if ev.GoogleID != "" {
		sb.WriteString(fmt.Sprintf("X-CALSYNC-GOOGLE-ID:%s\r\n", ev.GoogleID))
	}

	sb.WriteString("END:VEVENT\r\n")
	sb.WriteString("END:VCALENDAR\r\n")

	return sb.String()
}
