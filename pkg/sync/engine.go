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
	IsPrivate   bool
	ContentHash string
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
func (e *Engine) Plan(ctx context.Context, start, end time.Time, loc *time.Location) (*SyncPlan, error) {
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

	// 2. Fetch Google Calendar events (excluding virtual birthday events)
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
		workingEv := aEv.Clone()
		isPrivate := rules.IsPrivatePrefix(aEv.Summary)
		shouldSync, targetTransparency, isImmutable, reason := rules.ShouldSyncAppleToGoogle(workingEv, start, loc)
		if !shouldSync {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:      ActionSkip,
				Direction: "apple_to_google",
				Event:     aEv,
				Reason:    reason,
			})
			continue
		}

		workingEv.Transparency = targetTransparency
		workingEv.IsImmutable = isImmutable

		// Compute hash from source event before masking so updates are detected
		contentHash := aEv.ComputeHash()
		mapping, err := e.Store.GetByAppleUID(workingEv.UID)
		if err != nil {
			return nil, fmt.Errorf("error reading mapping for Apple UID %s: %w", workingEv.UID, err)
		}

		privateStr := ""
		if isPrivate {
			privateStr = " [PRIVATE MASKED]"
		}

		if mapping == nil {
			// Check if already present in Google with the matching Apple UID property
			if existingG, found := googleMapByAppleUID[workingEv.UID]; found {
				gHash := existingG.ComputeHash()
				if gHash == contentHash {
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:        ActionSkip,
						Direction:   "apple_to_google",
						Event:       workingEv,
						TargetID:    existingG.GoogleID,
						Reason:      "Already exists in Google with identical content; linking state",
						IsImmutable: isImmutable,
						IsPrivate:   isPrivate,
						ContentHash: contentHash,
					})
				} else {
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:        ActionUpdateInGoogle,
						Direction:   "apple_to_google",
						Event:       workingEv,
						TargetID:    existingG.GoogleID,
						Reason:      fmt.Sprintf("Content changed since last sync%s", privateStr),
						IsImmutable: isImmutable,
						IsPrivate:   isPrivate,
						ContentHash: contentHash,
					})
				}
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionCreateInGoogle,
					Direction:   "apple_to_google",
					Event:       workingEv,
					Reason:      fmt.Sprintf("New Apple event to sync (Transparency: %s)%s", workingEv.Transparency, privateStr),
					IsImmutable: isImmutable,
					IsPrivate:   isPrivate,
					ContentHash: contentHash,
				})
			}
		} else {
			// Mapping exists, compare hashes
			if mapping.ContentHash != contentHash {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionUpdateInGoogle,
					Direction:   "apple_to_google",
					Event:       workingEv,
					Mapping:     mapping,
					TargetID:    mapping.GoogleID,
					Reason:      fmt.Sprintf("Content changed in Apple Calendar%s", privateStr),
					IsImmutable: isImmutable,
					IsPrivate:   isPrivate,
					ContentHash: contentHash,
				})
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionSkip,
					Direction:   "apple_to_google",
					Event:       workingEv,
					Mapping:     mapping,
					TargetID:    mapping.GoogleID,
					Reason:      "Identical content; in sync",
					IsImmutable: isImmutable,
					IsPrivate:   isPrivate,
					ContentHash: contentHash,
				})
			}
		}
	}

	// 4. Process Google -> Apple
	for _, gEv := range googleEvents {
		if gEv.Origin == "apple" {
			continue
		}

		workingEv := gEv.Clone()
		shouldSync, targetTransparency, reason := rules.ShouldSyncGoogleToApple(workingEv, start, loc)
		if !shouldSync {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:      ActionSkip,
				Direction: "google_to_apple",
				Event:     gEv,
				Reason:    reason,
			})
			continue
		}

		workingEv.Transparency = targetTransparency
		isPrivate := rules.ApplyPrivacyMask(workingEv)

		// Compute hash on the source Google event to detect title/time/location updates
		contentHash := gEv.ComputeHash()

		mapping, err := e.Store.GetByGoogleID(gEv.GoogleID)
		if err != nil {
			return nil, fmt.Errorf("error reading mapping for Google ID %s: %w", gEv.GoogleID, err)
		}

		privateStr := ""
		if isPrivate {
			privateStr = " [PRIVATE MASKED]"
		}

		if mapping == nil {
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:        ActionCreateInApple,
				Direction:   "google_to_apple",
				Event:       workingEv,
				Reason:      fmt.Sprintf("Google event to sync to Apple Hjemme%s", privateStr),
				IsPrivate:   isPrivate,
				ContentHash: contentHash,
			})
		} else {
			if mapping.ContentHash != contentHash {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionUpdateInApple,
					Direction:   "google_to_apple",
					Event:       workingEv,
					Mapping:     mapping,
					TargetID:    mapping.AppleUID,
					Reason:      fmt.Sprintf("Google event updated%s", privateStr),
					IsPrivate:   isPrivate,
					ContentHash: contentHash,
				})
			} else {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:        ActionSkip,
					Direction:   "google_to_apple",
					Event:       workingEv,
					Mapping:     mapping,
					TargetID:    mapping.AppleUID,
					Reason:      "Google event already in sync",
					IsPrivate:   isPrivate,
					ContentHash: contentHash,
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
				ContentHash: act.ContentHash,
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
				act.Mapping.ContentHash = act.ContentHash
				act.Mapping.Summary = act.Event.Summary
				_ = e.Store.SaveMapping(act.Mapping)
			}
			_ = e.Store.RecordLog(act.Direction, "update", act.Event.UID, act.TargetID, act.Event.Summary, act.Reason)

		case ActionCreateInApple:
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
				ContentHash: act.ContentHash,
				IsImmutable: false,
			}
			if err := e.Store.SaveMapping(mapping); err != nil {
				return fmt.Errorf("failed to save mapping: %w", err)
			}
			_ = e.Store.RecordLog(act.Direction, "create", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)

		case ActionUpdateInApple:
			if act.IsImmutable {
				return fmt.Errorf("refusing to update immutable event '%s' in Apple Calendar", act.Event.Summary)
			}
			if err := e.AppleClient.PutEvent(e.AppleCalendarURL, act.Event); err != nil {
				return fmt.Errorf("failed to update Apple event '%s': %w", act.Event.Summary, err)
			}
			if act.Mapping != nil {
				act.Mapping.ContentHash = act.ContentHash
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
