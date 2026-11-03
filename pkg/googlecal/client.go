package googlecal

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"calendar-sync/pkg/models"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"
)

type Client struct {
	srv *calendar.Service
}

func NewClient(ctx context.Context, credFile, tokenFile string) (*Client, error) {
	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read credentials file %s: %w", credFile, err)
	}

	config, err := google.ConfigFromJSON(credBytes, calendar.CalendarScope)
	if err != nil {
		return nil, fmt.Errorf("failed to parse client secret: %w", err)
	}

	tokFile, err := os.Open(tokenFile)
	if err != nil {
		return nil, fmt.Errorf("failed to open token file %s: %w", tokenFile, err)
	}
	defer tokFile.Close()

	tok := &oauth2.Token{}
	if err := json.NewDecoder(tokFile).Decode(tok); err != nil {
		return nil, fmt.Errorf("failed to decode token: %w", err)
	}

	httpClient := config.Client(ctx, tok)
	srv, err := calendar.NewService(ctx, option.WithHTTPClient(httpClient))
	if err != nil {
		return nil, fmt.Errorf("failed to create calendar service: %w", err)
	}

	return &Client{srv: srv}, nil
}

// ListEvents queries Google Calendar for events in [start, end]
func (c *Client) ListEvents(calendarID string, start, end time.Time) ([]*models.Event, error) {
	tMin := start.UTC().Format(time.RFC3339)
	tMax := end.UTC().Format(time.RFC3339)

	resp, err := c.srv.Events.List(calendarID).
		ShowDeleted(false).
		SingleEvents(false). // We want recurrence rules preserved
		TimeMin(tMin).
		TimeMax(tMax).
		Do()
	if err != nil {
		return nil, fmt.Errorf("failed to list google events: %w", err)
	}

	var events []*models.Event
	for _, item := range resp.Items {
		if item.Status == "cancelled" {
			continue
		}
		// Skip Google Contacts virtual birthday events
		if item.EventType == "birthday" {
			continue
		}
		if strings.HasSuffix(item.Summary, "'s birthday") || strings.HasSuffix(item.Summary, "’s birthday") {
			continue
		}

		ev := &models.Event{
			GoogleID:    item.Id,
			GoogleETag:  strings.Trim(item.Etag, `"`),
			ETag:        strings.Trim(item.Etag, `"`),
			Origin:      "google",
			Summary:     item.Summary,
			Description: item.Description,
			Location:    item.Location,
			Recurrence:  item.Recurrence,
		}

		if item.Updated != "" {
			if t, err := time.Parse(time.RFC3339, item.Updated); err == nil {
				ev.LastModified = t
			}
		}

		// Check transparency
		if strings.EqualFold(item.Transparency, "transparent") {
			ev.Transparency = "transparent"
		} else {
			ev.Transparency = "opaque"
		}

		// Check extended properties for origin / Apple UID
		if item.ExtendedProperties != nil && item.ExtendedProperties.Private != nil {
			if appleUID, exists := item.ExtendedProperties.Private["calsync_apple_uid"]; exists && appleUID != "" {
				ev.UID = appleUID
				ev.Origin = "apple"
			}
			if appleCal, exists := item.ExtendedProperties.Private["calsync_apple_cal"]; exists {
				ev.AppleCalendar = appleCal
			}
		}

		if ev.UID == "" {
			ev.UID = item.Id
		}

		// Parse dates
		if item.Start != nil {
			if item.Start.Date != "" {
				ev.IsAllDay = true
				ev.StartDate = item.Start.Date
				if item.End != nil {
					ev.EndDate = item.End.Date
				}
			} else if item.Start.DateTime != "" {
				if t, err := time.Parse(time.RFC3339, item.Start.DateTime); err == nil {
					ev.StartDateTime = t
					ev.TimeZone = item.Start.TimeZone
				}
				if item.End != nil && item.End.DateTime != "" {
					if t, err := time.Parse(time.RFC3339, item.End.DateTime); err == nil {
						ev.EndDateTime = t
					}
				}
			}
		}

		events = append(events, ev)
	}

	return events, nil
}

func formatGoogleRecurrence(rules []string) []string {
	if len(rules) == 0 {
		return nil
	}
	var res []string
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		upper := strings.ToUpper(r)
		if strings.HasPrefix(upper, "RRULE:") || strings.HasPrefix(upper, "EXRULE:") ||
			strings.HasPrefix(upper, "RDATE:") || strings.HasPrefix(upper, "EXDATE:") {
			res = append(res, r)
		} else {
			res = append(res, "RRULE:"+r)
		}
	}
	return res
}

// InsertEvent creates an event in Google Calendar
func (c *Client) InsertEvent(calendarID string, ev *models.Event) (string, string, error) {
	gEvent := &calendar.Event{
		Summary:      ev.Summary,
		Description:  ev.Description,
		Location:     ev.Location,
		Transparency: ev.Transparency,
		Recurrence:   formatGoogleRecurrence(ev.Recurrence),
		ExtendedProperties: &calendar.EventExtendedProperties{
			Private: map[string]string{
				"calsync_apple_uid": ev.UID,
				"calsync_origin":    "apple",
				"calsync_apple_cal": ev.AppleCalendar,
			},
		},
	}

	if ev.IsAllDay {
		gEvent.Start = &calendar.EventDateTime{
			Date: ev.StartDate,
		}
		endD := ev.EndDate
		if endD == "" {
			endD = ev.StartDate
		}
		gEvent.End = &calendar.EventDateTime{
			Date: endD,
		}
	} else {
		tz := ev.TimeZone
		if tz == "" {
			tz = "Europe/Oslo"
		}
		gEvent.Start = &calendar.EventDateTime{
			DateTime: ev.StartDateTime.Format(time.RFC3339),
			TimeZone: tz,
		}
		endDT := ev.EndDateTime
		if endDT.IsZero() {
			endDT = ev.StartDateTime.Add(1 * time.Hour)
		}
		gEvent.End = &calendar.EventDateTime{
			DateTime: endDT.Format(time.RFC3339),
			TimeZone: tz,
		}
	}

	created, err := c.srv.Events.Insert(calendarID, gEvent).Do()
	if err != nil {
		return "", "", fmt.Errorf("failed to insert google event: %w", err)
	}

	return created.Id, strings.Trim(created.Etag, `"`), nil
}

// UpdateEvent updates an existing Google Calendar event
func (c *Client) UpdateEvent(calendarID, googleID string, ev *models.Event) (string, error) {
	gEvent, err := c.srv.Events.Get(calendarID, googleID).Do()
	if err != nil {
		return "", fmt.Errorf("failed to get google event %s: %w", googleID, err)
	}

	gEvent.Summary = ev.Summary
	gEvent.Description = ev.Description
	gEvent.Location = ev.Location
	gEvent.Transparency = ev.Transparency
	gEvent.Recurrence = formatGoogleRecurrence(ev.Recurrence)

	if gEvent.ExtendedProperties == nil {
		gEvent.ExtendedProperties = &calendar.EventExtendedProperties{}
	}
	if gEvent.ExtendedProperties.Private == nil {
		gEvent.ExtendedProperties.Private = make(map[string]string)
	}
	gEvent.ExtendedProperties.Private["calsync_apple_uid"] = ev.UID

	if ev.IsAllDay {
		gEvent.Start = &calendar.EventDateTime{
			Date: ev.StartDate,
		}
		endD := ev.EndDate
		if endD == "" {
			endD = ev.StartDate
		}
		gEvent.End = &calendar.EventDateTime{
			Date: endD,
		}
	} else {
		tz := ev.TimeZone
		if tz == "" {
			tz = "Europe/Oslo"
		}
		gEvent.Start = &calendar.EventDateTime{
			DateTime: ev.StartDateTime.Format(time.RFC3339),
			TimeZone: tz,
		}
		endDT := ev.EndDateTime
		if endDT.IsZero() {
			endDT = ev.StartDateTime.Add(1 * time.Hour)
		}
		gEvent.End = &calendar.EventDateTime{
			DateTime: endDT.Format(time.RFC3339),
			TimeZone: tz,
		}
	}

	// Google Calendar API invariant: cannot specify both UseDefault=true and Overrides
	if gEvent.Reminders != nil {
		if len(gEvent.Reminders.Overrides) > 0 {
			gEvent.Reminders.UseDefault = false
			gEvent.Reminders.ForceSendFields = []string{"UseDefault"}
		} else {
			gEvent.Reminders.UseDefault = true
			gEvent.Reminders.Overrides = nil
			gEvent.Reminders.NullFields = []string{"Overrides"}
		}
	}

	updated, err := c.srv.Events.Update(calendarID, googleID, gEvent).Do()
	if err != nil {
		return "", fmt.Errorf("failed to update google event %s: %w", googleID, err)
	}

	return strings.Trim(updated.Etag, `"`), nil
}

// DeleteEvent removes an event from Google Calendar
func (c *Client) DeleteEvent(calendarID, googleID string) error {
	err := c.srv.Events.Delete(calendarID, googleID).Do()
	if err != nil {
		return fmt.Errorf("failed to delete google event %s: %w", googleID, err)
	}
	return nil
}
