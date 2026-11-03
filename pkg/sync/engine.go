package sync

import (
	"context"
	"fmt"
	"time"

	"calendar-sync/pkg/caldav"
	"calendar-sync/pkg/googlecal"
	"calendar-sync/pkg/models"
	"calendar-sync/pkg/rules"
	"calendar-sync/pkg/storage"
)

type ActionType string

const (
	ActionCreateInGoogle ActionType = "create_in_google"
	ActionUpdateInGoogle ActionType = "update_in_google"
	ActionDeleteInGoogle ActionType = "delete_in_google"
	ActionCreateInApple  ActionType = "create_in_apple"
	ActionUpdateInApple  ActionType = "update_in_apple"
	ActionDeleteInApple  ActionType = "delete_in_apple"
	ActionSkip           ActionType = "skip"
)

type SyncAction struct {
	Type        ActionType
	Direction   string // "apple_to_google" or "google_to_apple"
	Event       *models.Event
	Mapping     *storage.EventMapping
	TargetID    string
	Reason      string
	IsImmutable bool
}

type SyncPlan struct {
	StartTime        time.Time
	EndTime          time.Time
	AppleEventCount  int
	GoogleEventCount int
	Actions          []*SyncAction
}

type Engine struct {
	AppleClient      *caldav.Client
	GoogleClient     *googlecal.Client
	Store            *storage.Store
	AppleCalendarURL string
	GoogleCalendarID string
}

func NewEngine(apple *caldav.Client, google *googlecal.Client, store *storage.Store, appleCalURL, googleCalID string) *Engine {
	return &Engine{
		AppleClient:      apple,
		GoogleClient:     google,
		Store:            store,
		AppleCalendarURL: appleCalURL,
		GoogleCalendarID: googleCalID,
	}
}

// Plan computes all sync actions without performing any side-effects
func (e *Engine) Plan(ctx context.Context, start, end time.Time) (*SyncPlan, error) {
	plan := &SyncPlan{
		StartTime: start,
		EndTime:   end,
	}

	// 1. Fetch Apple iCloud events
	appleEvents, err := e.AppleClient.FetchEvents(e.AppleCalendarURL, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch apple events: %w", err)
	}
	plan.AppleEventCount = len(appleEvents)

	// Index Apple events by UID
	appleMap := make(map[string]*models.Event)
	for _, ev := range appleEvents {
		appleMap[ev.UID] = ev
	}

	// 2. Fetch Google Calendar events
	googleEvents, err := e.GoogleClient.ListEvents(e.GoogleCalendarID, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch google events: %w", err)
	}
	plan.GoogleEventCount = len(googleEvents)

	// Index Google events by ID and by AppleUID (if tagged)
	googleMapByID := make(map[string]*models.Event)
	googleMapByAppleUID := make(map[string]*models.Event)
	for _, ev := range googleEvents {
		googleMapByID[ev.GoogleID] = ev
		if ev.Origin == "apple" && ev.UID != "" {
			googleMapByAppleUID[ev.UID] = ev
		}
	}

	// 3. Process Apple -> Google
	for _, aEv := range appleEvents {
		shouldSync, targetTransparency, isImmutable := rules.ShouldSyncAppleToGoogle(aEv)
		aEv.Transparency = targetTransparency
		aEv.IsImmutable = isImmutable

		if !shouldSync {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:      ActionSkip,
				Direction: "apple_to_google",
				Event:     aEv,
				Reason:    "Filtered by rules (origin Google or birthday)",
			})
			continue
		}

		contentHash := aEv.ComputeHash()
		mapping, err := e.Store.GetByAppleUID(aEv.UID)
		if err != nil {
			return nil, fmt.Errorf("error reading mapping for Apple UID %s: %w", aEv.UID, err)
		}

		if mapping == nil {
			// Check if already present in Google with the matching Apple UID property
			if existingG, found := googleMapByAppleUID[aEv.UID]; found {
				// Event exists in Google; verify content hash
				gHash := existingG.ComputeHash()
				if gHash == contentHash {
					// In sync, just need to record mapping
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:        ActionSkip,
						Direction:   "apple_to_google",
						Event:       aEv,
						TargetID:    existingG.GoogleID,
						Reason:      "Already exists in Google with identical content; linking state",
						IsImmutable: isImmutable,
					})
				} else {
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:        ActionUpdateInGoogle,
						Direction:   "apple_to_google",
						Event:       aEv,
						TargetID:    existingG.GoogleID,
						Reason:      "Content changed since last sync",
						IsImmutable: isImmutable,
					})
				}
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionCreateInGoogle,
					Direction:   "apple_to_google",
					Event:       aEv,
					Reason:      fmt.Sprintf("New Apple event to sync (Transparency: %s)", aEv.Transparency),
					IsImmutable: isImmutable,
				})
			}
		} else {
			// Mapping exists, compare hashes
			if mapping.ContentHash != contentHash {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionUpdateInGoogle,
					Direction:   "apple_to_google",
					Event:       aEv,
					Mapping:     mapping,
					TargetID:    mapping.GoogleID,
					Reason:      "Content changed in Apple Calendar",
					IsImmutable: isImmutable,
				})
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionSkip,
					Direction:   "apple_to_google",
					Event:       aEv,
					Mapping:     mapping,
					TargetID:    mapping.GoogleID,
					Reason:      "Identical content; in sync",
					IsImmutable: isImmutable,
				})
			}
		}
	}

	// 4. Process Google -> Apple (CrossFit / PT bookings)
	for _, gEv := range googleEvents {
		if gEv.Origin == "apple" {
			// Origin is Apple; skip to prevent loop
			continue
		}

		shouldSync, targetTransparency := rules.ShouldSyncGoogleToApple(gEv)
		if !shouldSync {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:      ActionSkip,
				Direction: "google_to_apple",
				Event:     gEv,
				Reason:    "Non-CrossFit/PT appointment; excluded from sync",
			})
			continue
		}

		gEv.Transparency = targetTransparency
		contentHash := gEv.ComputeHash()

		mapping, err := e.Store.GetByGoogleID(gEv.GoogleID)
		if err != nil {
			return nil, fmt.Errorf("error reading mapping for Google ID %s: %w", gEv.GoogleID, err)
		}

		if mapping == nil {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:      ActionCreateInApple,
				Direction: "google_to_apple",
				Event:     gEv,
				Reason:    "CrossFit / PT booking to sync to Apple Hjemme",
			})
		} else {
			if mapping.ContentHash != contentHash {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:      ActionUpdateInApple,
					Direction: "google_to_apple",
					Event:     gEv,
					Mapping:   mapping,
					TargetID:  mapping.AppleUID,
					Reason:    "CrossFit / PT booking updated in Google",
				})
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:      ActionSkip,
					Direction: "google_to_apple",
					Event:     gEv,
					Mapping:   mapping,
					TargetID:  mapping.AppleUID,
					Reason:    "CrossFit / PT booking already in sync",
				})
			}
		}
	}

	return plan, nil
}

// Execute performs the planned actions or displays them if dryRun is true
func (e *Engine) Execute(ctx context.Context, plan *SyncPlan, dryRun bool) error {
	for _, act := range plan.Actions {
		if act.Type == ActionSkip {
			continue
		}

		if dryRun {
			// Dry-run mode: do not write
			continue
		}

		switch act.Type {
		case ActionCreateInGoogle:
			gid, err := e.GoogleClient.InsertEvent(e.GoogleCalendarID, act.Event)
			if err != nil {
				return fmt.Errorf("failed to create Google event for '%s': %w", act.Event.Summary, err)
			}
			act.TargetID = gid

			mapping := &storage.EventMapping{
				Direction:   act.Direction,
				AppleUID:    act.Event.UID,
				AppleHref:   act.Event.AppleHref,
				AppleETag:   act.Event.AppleETag,
				GoogleID:    gid,
				Summary:     act.Event.Summary,
				ContentHash: act.Event.ComputeHash(),
				IsImmutable: act.IsImmutable,
			}
			if err := e.Store.SaveMapping(mapping); err != nil {
				return fmt.Errorf("failed to save mapping: %w", err)
			}
			_ = e.Store.RecordLog(act.Direction, "create", act.Event.UID, gid, act.Event.Summary, act.Reason)

		case ActionUpdateInGoogle:
			if err := e.GoogleClient.UpdateEvent(e.GoogleCalendarID, act.TargetID, act.Event); err != nil {
				return fmt.Errorf("failed to update Google event %s: %w", act.TargetID, err)
			}
			if act.Mapping != nil {
				act.Mapping.ContentHash = act.Event.ComputeHash()
				act.Mapping.Summary = act.Event.Summary
				_ = e.Store.SaveMapping(act.Mapping)
			}
			_ = e.Store.RecordLog(act.Direction, "update", act.Event.UID, act.TargetID, act.Event.Summary, act.Reason)

		case ActionCreateInApple:
			// Assign a new Apple UID if needed
			if act.Event.UID == "" || act.Event.UID == act.Event.GoogleID {
				act.Event.UID = fmt.Sprintf("calsync-%s", act.Event.GoogleID)
			}
			if err := e.AppleClient.PutEvent(e.AppleCalendarURL, act.Event); err != nil {
				return fmt.Errorf("failed to create Apple event for '%s': %w", act.Event.Summary, err)
			}

			mapping := &storage.EventMapping{
				Direction:   act.Direction,
				AppleUID:    act.Event.UID,
				GoogleID:    act.Event.GoogleID,
				Summary:     act.Event.Summary,
				ContentHash: act.Event.ComputeHash(),
				IsImmutable: false,
			}
			if err := e.Store.SaveMapping(mapping); err != nil {
				return fmt.Errorf("failed to save mapping: %w", err)
			}
			_ = e.Store.RecordLog(act.Direction, "create", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)

		case ActionUpdateInApple:
			if act.IsImmutable {
				// Strict safeguard: Kid custody schedules must never be modified in Apple
				return fmt.Errorf("refusing to update immutable event '%s' in Apple Calendar", act.Event.Summary)
			}
			if err := e.AppleClient.PutEvent(e.AppleCalendarURL, act.Event); err != nil {
				return fmt.Errorf("failed to update Apple event '%s': %w", act.Event.Summary, err)
			}
			if act.Mapping != nil {
				act.Mapping.ContentHash = act.Event.ComputeHash()
				act.Mapping.Summary = act.Event.Summary
				_ = e.Store.SaveMapping(act.Mapping)
			}
			_ = e.Store.RecordLog(act.Direction, "update", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)

		case ActionDeleteInGoogle:
			if err := e.GoogleClient.DeleteEvent(e.GoogleCalendarID, act.TargetID); err != nil {
				return fmt.Errorf("failed to delete Google event %s: %w", act.TargetID, err)
			}
			if act.Mapping != nil {
				_ = e.Store.DeleteMapping(act.Mapping.ID)
			}
			_ = e.Store.RecordLog(act.Direction, "delete", act.Event.UID, act.TargetID, act.Event.Summary, act.Reason)

		case ActionDeleteInApple:
			if act.IsImmutable {
				return fmt.Errorf("refusing to delete immutable event '%s' in Apple Calendar", act.Event.Summary)
			}
			if err := e.AppleClient.DeleteEvent(act.Event.AppleHref, act.Event.AppleETag); err != nil {
				return fmt.Errorf("failed to delete Apple event: %w", err)
			}
			if act.Mapping != nil {
				_ = e.Store.DeleteMapping(act.Mapping.ID)
			}
			_ = e.Store.RecordLog(act.Direction, "delete", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)
		}
	}

	return nil
}
