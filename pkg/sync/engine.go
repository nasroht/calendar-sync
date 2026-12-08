package sync

import (
	"context"
	"fmt"
	"strings"
	"time"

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
	Type            ActionType
	Direction       string // "apple_to_google" or "google_to_apple" or "two_way"
	Event           *models.Event
	Mapping         *storage.EventMapping
	TargetID        string
	Reason          string
	IsImmutable     bool
	IsPrivate       bool
	BaseAppleHash   string
	BaseGoogleHash  string
	BaseTimeHash    string
	CalendarURL     string // Target Apple calendar collection URL
	TargetCalendar  string // "family" or "private"
}

type SyncPlan struct {
	StartTime        time.Time
	EndTime          time.Time
	AppleEventCount  int
	GoogleEventCount int
	Actions          []*SyncAction
}

type AppleCalendar interface {
	FetchEvents(calendarHref string, start, end time.Time) ([]*models.Event, error)
	PutEvent(calendarHref string, ev *models.Event) (string, error)
	DeleteEvent(eventHref string, etag string) error
}

type GoogleCalendar interface {
	ListEvents(calendarID string, start, end time.Time) ([]*models.Event, error)
	InsertEvent(calendarID string, ev *models.Event) (string, string, error)
	UpdateEvent(calendarID, googleID string, ev *models.Event) (string, error)
	DeleteEvent(calendarID, googleID string) error
}

type Engine struct {
	AppleClient      AppleCalendar
	GoogleClient     GoogleCalendar
	Store            *storage.Store
	FamilyCalURL     string
	PrivateCalURL    string
	AppleCalendarURL string // Fallback alias to FamilyCalURL
	GoogleCalendarID string
}

func NewEngine(apple AppleCalendar, google GoogleCalendar, store *storage.Store, appleCalURL, googleCalID string) *Engine {
	return &Engine{
		AppleClient:      apple,
		GoogleClient:     google,
		Store:            store,
		FamilyCalURL:     appleCalURL,
		AppleCalendarURL: appleCalURL,
		GoogleCalendarID: googleCalID,
	}
}

func (e *Engine) WithPrivateCalendar(privateCalURL string) *Engine {
	e.PrivateCalURL = privateCalURL
	return e
}

// Plan executes Git-style 3-way reconciliation between Apple Calendar, Google Calendar, and SQLite baseline
func (e *Engine) Plan(ctx context.Context, start, end time.Time, loc *time.Location) (*SyncPlan, error) {
	plan := &SyncPlan{
		StartTime: start,
		EndTime:   end,
	}

	// 1. Fetch live Apple events from Family Calendar and (optionally) Private iCloud Calendar
	var appleEvents []*models.Event
	familyURL := e.FamilyCalURL
	if familyURL == "" {
		familyURL = e.AppleCalendarURL
	}

	if familyURL != "" {
		fEvents, err := e.AppleClient.FetchEvents(familyURL, start, end)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch family apple events: %w", err)
		}
		for _, ev := range fEvents {
			ev.AppleCalendar = "family"
			appleEvents = append(appleEvents, ev)
		}
	}

	if e.PrivateCalURL != "" {
		pEvents, err := e.AppleClient.FetchEvents(e.PrivateCalURL, start, end)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch private apple events: %w", err)
		}
		for _, ev := range pEvents {
			ev.AppleCalendar = "private"
			appleEvents = append(appleEvents, ev)
		}
	}
	plan.AppleEventCount = len(appleEvents)

	// 2. Fetch live Google events (virtual contact birthdays already filtered at client level)
	googleEvents, err := e.GoogleClient.ListEvents(e.GoogleCalendarID, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch google events: %w", err)
	}
	plan.GoogleEventCount = len(googleEvents)

	// Index Apple events by UID and by GoogleID (if tagged)
	appleByUID := make(map[string]*models.Event)
	appleByGoogleID := make(map[string]*models.Event)
	for _, ev := range appleEvents {
		appleByUID[ev.UID] = ev
		if ev.GoogleID != "" {
			appleByGoogleID[ev.GoogleID] = ev
		} else if strings.HasPrefix(ev.UID, "calsync-") {
			appleByGoogleID[strings.TrimPrefix(ev.UID, "calsync-")] = ev
		}
	}

	// Index Google events by ID and by AppleUID (if tagged)
	googleByID := make(map[string]*models.Event)
	googleByAppleUID := make(map[string]*models.Event)
	for _, ev := range googleEvents {
		googleByID[ev.GoogleID] = ev
		if ev.Origin == "apple" && ev.UID != "" {
			googleByAppleUID[ev.UID] = ev
		}
	}

	// Track which events have been processed in 3-way pass
	processedAppleUIDs := make(map[string]bool)
	processedGoogleIDs := make(map[string]bool)

	// =========================================================================
	// PASS 1: Reconcile all existing active mappings (The 3-Way Merge Core)
	// =========================================================================
	activeMappings, err := e.Store.GetAllActiveMappings()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch active mappings: %w", err)
	}

	for _, m := range activeMappings {
		aEv, aExists := appleByUID[m.AppleUID]
		gEv, gExists := googleByID[m.GoogleID]

		if aExists {
			processedAppleUIDs[m.AppleUID] = true
		}
		if gExists {
			processedGoogleIDs[m.GoogleID] = true
		}

		// ---------------------------------------------------------------------
		// Case 1.1: Event exists in BOTH Apple and Google -> 3-Way Diff
		// ---------------------------------------------------------------------
		if aExists && gExists {
			isPrivCal := e.isPrivateAppleEvent(aEv, m)
			workingAppleEv := aEv.Clone()
			if m.IsImmutable {
				workingAppleEv.Transparency = "transparent"
			}
			currAppleHash := workingAppleEv.ComputeHash()
			currGoogleHash := gEv.ComputeHash()

			appleChanged := (currAppleHash != m.BaseAppleHash)
			googleChanged := (currGoogleHash != m.BaseGoogleHash)

			if !appleChanged && !googleChanged {
				if !isPrivCal && !m.IsImmutable && isGoogleOriginPTEvent(gEv) {
					needsAppleMask := strings.TrimSpace(aEv.Summary) != rules.PTMaskedSummary ||
						strings.TrimSpace(aEv.Description) != "" ||
						strings.TrimSpace(aEv.Location) != ""
					if needsAppleMask {
						workingEv, isPrivFlag := buildAppleUpdateFromGoogle(gEv, m, isPrivCal)
						plan.Actions = append(plan.Actions, &SyncAction{
							Type:           ActionUpdateInApple,
							Direction:      "google_to_apple",
							Event:          workingEv,
							Mapping:        m,
							TargetID:       m.AppleUID,
							Reason:         "Masking PT event to 'Crossfit' in Apple Hjemme",
							IsImmutable:    m.IsImmutable,
							IsPrivate:      isPrivFlag,
							BaseAppleHash:  workingEv.ComputeHash(),
							BaseGoogleHash: currGoogleHash,
							BaseTimeHash:   gEv.TimeHash(),
						})
						continue
					}
					if !m.IsPrivateMasked {
						plan.Actions = append(plan.Actions, &SyncAction{
							Type:           ActionSkip,
							Direction:      "two_way",
							Event:          gEv,
							Mapping:        m,
							TargetID:       m.GoogleID,
							Reason:         "In sync (PT event already masked; updated privacy flag)",
							IsImmutable:    m.IsImmutable,
							IsPrivate:      true,
							BaseAppleHash:  m.BaseAppleHash,
							BaseGoogleHash: m.BaseGoogleHash,
							BaseTimeHash:   m.BaseTimeHash,
						})
						continue
					}
				}
				// Neither side changed -> fully in sync
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:           ActionSkip,
					Direction:      "two_way",
					Event:          gEv,
					Mapping:        m,
					TargetID:       m.GoogleID,
					Reason:         "In sync (both match baseline snapshot)",
					IsImmutable:    m.IsImmutable,
					IsPrivate:      m.IsPrivateMasked,
					BaseAppleHash:  m.BaseAppleHash,
					BaseGoogleHash: m.BaseGoogleHash,
					BaseTimeHash:   m.BaseTimeHash,
				})
				continue
			}

			// Guard against recurring baseline drift from legacy normalized snapshots or identical concurrent convergence
			appleETagUnchanged := m.AppleETag != "" && aEv.AppleETag == m.AppleETag
			googleETagUnchanged := m.GoogleETag != "" && gEv.GoogleETag == m.GoogleETag
			isLegacyAppleMigration := appleChanged && !googleChanged && len(workingAppleEv.Recurrence) > 0 && appleETagUnchanged
			isLegacyGoogleMigration := googleChanged && !appleChanged && len(gEv.Recurrence) > 0 && googleETagUnchanged
			isDualConvergence := appleChanged && googleChanged

			if (isLegacyAppleMigration || isLegacyGoogleMigration || isDualConvergence) &&
				eventsEquivalent(workingAppleEv, gEv, m, isPrivCal, loc) {
				updated := *m
				updated.AppleETag = aEv.AppleETag
				updated.GoogleETag = gEv.GoogleETag
				skipReason := "In sync (aligned recurring baseline snapshot)"
				if isDualConvergence {
					skipReason = "In sync (Apple and Google hold identical event state)"
				}
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:           ActionSkip,
					Direction:      "two_way",
					Event:          gEv,
					Mapping:        &updated,
					TargetID:       m.GoogleID,
					Reason:         skipReason,
					IsImmutable:    m.IsImmutable,
					IsPrivate:      m.IsPrivateMasked,
					BaseAppleHash:  currAppleHash,
					BaseGoogleHash: currGoogleHash,
					BaseTimeHash:   aEv.TimeHash(),
				})
				continue
			}

			// Subcase: Google changed, Apple did NOT change -> Push Google -> Apple
			if googleChanged && !appleChanged {
				if m.IsImmutable {
					// Custody events are strictly immutable in Apple Calendar: restore Google to match Apple!
					workingEv := buildGoogleUpdateFromApple(aEv, gEv, m, start, loc)
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:           ActionUpdateInGoogle,
						Direction:      "apple_to_google",
						Event:          workingEv,
						Mapping:        m,
						TargetID:       m.GoogleID,
						Reason:         "Custody is strictly immutable in Apple -> restoring Google Calendar to match Apple",
						IsImmutable:    true,
						IsPrivate:      false,
						BaseAppleHash:  currAppleHash,
						BaseGoogleHash: workingEv.ComputeHash(),
						BaseTimeHash:   aEv.TimeHash(),
					})
					continue
				}

				workingEv, isPrivFlag := buildAppleUpdateFromGoogle(gEv, m, isPrivCal)
				targetCalName := "Hjemme"
				if isPrivCal {
					targetCalName = "Privat iCloud"
				}

				plan.Actions = append(plan.Actions, &SyncAction{
					Type:           ActionUpdateInApple,
					Direction:      "google_to_apple",
					Event:          workingEv,
					Mapping:        m,
					TargetID:       m.AppleUID,
					Reason:         fmt.Sprintf("Modified in Google Calendar -> updating Apple %s", targetCalName),
					IsImmutable:    m.IsImmutable,
					IsPrivate:      isPrivFlag,
					BaseAppleHash:  workingEv.ComputeHash(),
					BaseGoogleHash: currGoogleHash,
					BaseTimeHash:   gEv.TimeHash(),
				})
				continue
			}

			// Subcase: Apple changed, Google did NOT change -> THE DENTIST SCENARIO!
			// (e.g. Ex-wife rescheduled dentist appointment on her iPhone)
			if appleChanged && !googleChanged {
				workingEv := buildGoogleUpdateFromApple(aEv, gEv, m, start, loc)
				reason := "Modified in Apple Hjemme (ex-wife/family) -> updating Google Calendar"
				if isPrivCal {
					reason = "Modified in Apple Privat iCloud -> updating Google Calendar"
				}

				plan.Actions = append(plan.Actions, &SyncAction{
					Type:           ActionUpdateInGoogle,
					Direction:      "apple_to_google",
					Event:          workingEv,
					Mapping:        m,
					TargetID:       m.GoogleID,
					Reason:         reason,
					IsImmutable:    m.IsImmutable,
					IsPrivate:      m.IsPrivateMasked,
					BaseAppleHash:  currAppleHash,
					BaseGoogleHash: workingEv.ComputeHash(),
					BaseTimeHash:   aEv.TimeHash(),
				})
				continue
			}

			// Subcase: BOTH modified concurrently -> Conflict Resolution (LWW)
			if appleChanged && googleChanged {
				if m.IsImmutable || aEv.LastModified.After(gEv.LastModified) {
					// Apple is newer, or event is immutable custody (Apple is strictly authoritative)
					workingEv := buildGoogleUpdateFromApple(aEv, gEv, m, start, loc)
					plan.Actions = append(plan.Actions, &SyncAction{
						Type:           ActionUpdateInGoogle,
						Direction:      "apple_to_google",
						Event:          workingEv,
						Mapping:        m,
						TargetID:       m.GoogleID,
						Reason:         "Concurrent edit: Apple is newer (LWW) -> updating Google Calendar",
						IsImmutable:    m.IsImmutable,
						IsPrivate:      m.IsPrivateMasked,
						BaseAppleHash:  currAppleHash,
						BaseGoogleHash: workingEv.ComputeHash(),
						BaseTimeHash:   aEv.TimeHash(),
					})
				} else {
					// Google is newer
					workingEv, isPrivFlag := buildAppleUpdateFromGoogle(gEv, m, isPrivCal)
					targetCalName := "Hjemme"
					if isPrivCal {
						targetCalName = "Privat iCloud"
					}

					plan.Actions = append(plan.Actions, &SyncAction{
						Type:           ActionUpdateInApple,
						Direction:      "google_to_apple",
						Event:          workingEv,
						Mapping:        m,
						TargetID:       m.AppleUID,
						Reason:         fmt.Sprintf("Concurrent edit: Google is newer (LWW) -> updating Apple %s", targetCalName),
						IsImmutable:    m.IsImmutable,
						IsPrivate:      isPrivFlag,
						BaseAppleHash:  workingEv.ComputeHash(),
						BaseGoogleHash: currGoogleHash,
						BaseTimeHash:   gEv.TimeHash(),
					})
				}
				continue
			}
		}

		// ---------------------------------------------------------------------
		// Case 1.2: Exists in Google, but MISSING in Apple (Deleted on iPhone)
		// ---------------------------------------------------------------------
		if !aExists && gExists {
			if m.IsImmutable {
				// Kid custody is immutable in Apple; if outside window or missing, skip
				continue
			}
			// Event was deleted in Apple -> propagate deletion to Google
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:        ActionDeleteInGoogle,
				Direction:   "apple_to_google",
				Event:       gEv,
				Mapping:     m,
				TargetID:    m.GoogleID,
				Reason:      "Deleted in Apple Hjemme -> deleting from Google Calendar (tombstone)",
				IsImmutable: false,
			})
			continue
		}

		// ---------------------------------------------------------------------
		// Case 1.3: Exists in Apple, but MISSING in Google (Deleted on Android)
		// ---------------------------------------------------------------------
		if aExists && !gExists {
			if m.IsImmutable {
				// Kid custody invariant: NEVER delete custody in Apple!
				continue
			}
			// Event was deleted in Google -> propagate deletion to Apple
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:        ActionDeleteInApple,
				Direction:   "google_to_apple",
				Event:       aEv,
				Mapping:     m,
				TargetID:    m.AppleUID,
				Reason:      "Deleted in Google Calendar -> deleting from Apple Hjemme (tombstone)",
				IsImmutable: false,
			})
			continue
		}
	}

	// =========================================================================
	// PASS 2: Discover brand new Apple events (Created in Apple Hjemme)
	// =========================================================================
	for _, aEv := range appleEvents {
		if processedAppleUIDs[aEv.UID] {
			continue
		}

		// Anti-zombie safeguard: check if this Apple UID was previously deleted
		tomb, err := e.Store.GetTombstoneByAppleUID(aEv.UID)
		if err == nil && tomb != nil {
			// Tombstone active: do not resurrect
			continue
		}

		workingEv := aEv.Clone()
		var shouldSync bool
		var targetTransparency string
		var isImmutable bool
		var reason string
		var isPrivate bool

		if aEv.AppleCalendar == "private" {
			if aEv.Origin == "google" {
				continue
			}
			if !rules.NormalizeToWindow(workingEv, start, loc) {
				continue
			}
			shouldSync = true
			targetTransparency = "opaque"
			isImmutable = false
			isPrivate = false
			reason = "Personal appointment from Privat iCloud"
		} else {
			isPrivate = rules.IsPrivatePrefix(aEv.Summary)
			shouldSync, targetTransparency, isImmutable, reason = rules.ShouldSyncAppleToGoogle(workingEv, start, loc)
			if !shouldSync {
				plan.Actions = append(plan.Actions, &SyncAction{
					Type:      ActionSkip,
					Direction: "apple_to_google",
					Event:     aEv,
					Reason:    reason,
				})
				continue
			}
		}

		workingEv.Transparency = targetTransparency
		workingEv.IsImmutable = isImmutable

		rawAppleForHash := aEv.Clone()
		rawAppleForHash.Transparency = targetTransparency
		rawAppleForHash.IsImmutable = isImmutable
		rawAppleHash := rawAppleForHash.ComputeHash()

		// Check if already in Google by tag (e.g. SQLite was deleted, but Google already has the event!)
		if existingG, found := googleByAppleUID[workingEv.UID]; found {
			processedGoogleIDs[existingG.GoogleID] = true
			processedAppleUIDs[workingEv.UID] = true
			newMapping := &storage.EventMapping{
				AppleUID:        workingEv.UID,
				AppleHref:       workingEv.AppleHref,
				AppleETag:       workingEv.AppleETag,
				GoogleID:        existingG.GoogleID,
				GoogleETag:      existingG.GoogleETag,
				Summary:         workingEv.Summary,
				BaseAppleHash:   rawAppleHash,
				BaseGoogleHash:  existingG.ComputeHash(),
				BaseTimeHash:    aEv.TimeHash(),
				IsPrivateMasked: isPrivate || rules.IsPrivatePrefix(existingG.Summary),
				IsImmutable:     isImmutable,
				Status:          "active",
			}
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:           ActionSkip,
				Direction:      "apple_to_google",
				Event:          workingEv,
				Mapping:        newMapping,
				TargetID:       existingG.GoogleID,
				Reason:         "Re-adopted existing link via extended properties (SQLite baseline restored)",
				IsImmutable:    isImmutable,
				IsPrivate:      isPrivate,
				BaseAppleHash:  rawAppleHash,
				BaseGoogleHash: existingG.ComputeHash(),
				BaseTimeHash:   aEv.TimeHash(),
			})
			continue
		}

		createReason := reason
		if createReason == "" {
			createReason = fmt.Sprintf("New Apple event to sync (Transparency: %s)", workingEv.Transparency)
		}

		plan.Actions = append(plan.Actions, &SyncAction{
			Type:           ActionCreateInGoogle,
			Direction:      "apple_to_google",
			Event:          workingEv,
			Reason:         createReason,
			IsImmutable:    isImmutable,
			IsPrivate:      isPrivate,
			BaseAppleHash:  rawAppleHash,
			BaseTimeHash:   aEv.TimeHash(),
		})
	}

	// =========================================================================
	// PASS 3: Discover brand new Google events (Created on Android / Web)
	// =========================================================================
	for _, gEv := range googleEvents {
		if processedGoogleIDs[gEv.GoogleID] {
			continue
		}
		if gEv.Origin == "apple" {
			continue
		}

		// Anti-zombie safeguard: check if this Google ID was previously deleted
		tomb, err := e.Store.GetTombstoneByGoogleID(gEv.GoogleID)
		if err == nil && tomb != nil {
			continue
		}

		workingEv := gEv.Clone()

		// Check if already in Apple by tag (e.g. SQLite was deleted, but Apple already has the event!)
		if existingA, found := appleByGoogleID[gEv.GoogleID]; found {
			processedAppleUIDs[existingA.UID] = true
			processedGoogleIDs[gEv.GoogleID] = true
			isPrivate := rules.IsPrivatePrefix(gEv.Summary) || (!e.isPrivateAppleEvent(existingA, nil) && isGoogleOriginPTEvent(gEv))
			newMapping := &storage.EventMapping{
				AppleUID:        existingA.UID,
				AppleHref:       existingA.AppleHref,
				AppleETag:       existingA.AppleETag,
				GoogleID:        gEv.GoogleID,
				GoogleETag:      gEv.GoogleETag,
				Summary:         gEv.Summary,
				BaseAppleHash:   existingA.ComputeHash(),
				BaseGoogleHash:  gEv.ComputeHash(),
				BaseTimeHash:    gEv.TimeHash(),
				IsPrivateMasked: isPrivate,
				IsImmutable:     false,
				Status:          "active",
			}
			plan.Actions = append(plan.Actions, &SyncAction{
				Type:           ActionSkip,
				Direction:      "google_to_apple",
				Event:          gEv,
				Mapping:        newMapping,
				TargetID:       existingA.UID,
				Reason:         "Re-adopted existing link via CalDAV tags (SQLite baseline restored)",
				IsPrivate:      isPrivate,
				BaseAppleHash:  existingA.ComputeHash(),
				BaseGoogleHash: gEv.ComputeHash(),
				BaseTimeHash:   gEv.TimeHash(),
			})
			continue
		}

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

		isXPrefix := rules.IsPrivatePrefix(gEv.Summary)
		isPT := !isXPrefix && isGoogleOriginPTEvent(gEv)
		targetCalURL := familyURL
		targetCalName := "family"
		targetReason := "New Google event to sync to Apple Hjemme"

		if isXPrefix && e.PrivateCalURL != "" {
			// Option A: Prefix X goes to Privat iCloud unmasked!
			targetCalURL = e.PrivateCalURL
			targetCalName = "private"
			targetReason = "Private event (X prefix) -> routed unmasked to Privat iCloud"
			workingEv.Summary = stripXPrefix(gEv.Summary)
		} else if isXPrefix {
			rules.ApplyPrivacyMask(workingEv)
		} else if isPT {
			rules.ApplyPTMask(workingEv)
			targetReason = "New Google PT event -> masked to 'Crossfit' in Apple Hjemme"
		}

		plan.Actions = append(plan.Actions, &SyncAction{
			Type:           ActionCreateInApple,
			Direction:      "google_to_apple",
			Event:          workingEv,
			CalendarURL:    targetCalURL,
			TargetCalendar: targetCalName,
			Reason:         targetReason,
			IsPrivate:      isXPrefix || isPT,
			BaseAppleHash:  workingEv.ComputeHash(),
			BaseGoogleHash: gEv.ComputeHash(),
			BaseTimeHash:   gEv.TimeHash(),
		})
	}

	return plan, nil
}

// Execute performs the planned actions atomically and updates the baseline state store
func (e *Engine) Execute(ctx context.Context, plan *SyncPlan, dryRun bool) error {
	for _, act := range plan.Actions {
		if act.Type == ActionSkip {
			// Persist newly re-adopted or migrated baseline snapshots without touching unchanged mappings
			if !dryRun && act.Mapping != nil && act.BaseAppleHash != "" {
				if act.Mapping.ID == 0 ||
					act.Mapping.BaseAppleHash != act.BaseAppleHash ||
					act.Mapping.BaseGoogleHash != act.BaseGoogleHash ||
					act.Mapping.BaseTimeHash != act.BaseTimeHash ||
					act.Mapping.IsPrivateMasked != act.IsPrivate {
					act.Mapping.BaseAppleHash = act.BaseAppleHash
					act.Mapping.BaseGoogleHash = act.BaseGoogleHash
					act.Mapping.BaseTimeHash = act.BaseTimeHash
					if act.IsPrivate {
						act.Mapping.IsPrivateMasked = true
					}
					_ = e.Store.SaveMapping(act.Mapping)
				}
			}
			continue
		}

		if dryRun {
			continue
		}

		switch act.Type {
		case ActionCreateInGoogle:
			gid, newETag, err := e.GoogleClient.InsertEvent(e.GoogleCalendarID, act.Event)
			if err != nil {
				return fmt.Errorf("failed to create Google event for '%s': %w", act.Event.Summary, err)
			}
			act.TargetID = gid

			mapping := &storage.EventMapping{
				AppleUID:        act.Event.UID,
				AppleHref:       act.Event.AppleHref,
				AppleETag:       act.Event.AppleETag,
				GoogleID:        gid,
				GoogleETag:      newETag,
				Summary:         act.Event.Summary,
				BaseAppleHash:   act.BaseAppleHash,
				BaseGoogleHash:  act.Event.ComputeHash(),
				BaseTimeHash:    act.BaseTimeHash,
				IsPrivateMasked: act.IsPrivate,
				IsImmutable:     act.IsImmutable,
				Status:          "active",
			}
			if err := e.Store.SaveMapping(mapping); err != nil {
				return fmt.Errorf("failed to save mapping: %w", err)
			}
			_ = e.Store.RecordLog("two_way", "create_in_google", act.Event.UID, gid, act.Event.Summary, act.Reason)

		case ActionUpdateInGoogle:
			newETag, err := e.GoogleClient.UpdateEvent(e.GoogleCalendarID, act.TargetID, act.Event)
			if err != nil {
				return fmt.Errorf("failed to update Google event %s: %w", act.TargetID, err)
			}
			if act.Mapping != nil {
				act.Mapping.GoogleETag = newETag
				act.Mapping.BaseAppleHash = act.BaseAppleHash
				act.Mapping.BaseGoogleHash = act.BaseGoogleHash
				act.Mapping.BaseTimeHash = act.BaseTimeHash
				_ = e.Store.SaveMapping(act.Mapping)
			}
			_ = e.Store.RecordLog("two_way", "update_in_google", act.Event.UID, act.TargetID, act.Event.Summary, act.Reason)

		case ActionCreateInApple:
			targetCal := act.CalendarURL
			if targetCal == "" {
				targetCal = e.FamilyCalURL
				if targetCal == "" {
					targetCal = e.AppleCalendarURL
				}
			}
			if act.Event.UID == "" || act.Event.UID == act.Event.GoogleID {
				act.Event.UID = fmt.Sprintf("calsync-%s", act.Event.GoogleID)
			}
			newETag, err := e.AppleClient.PutEvent(targetCal, act.Event)
			if err != nil {
				return fmt.Errorf("failed to create Apple event for '%s': %w", act.Event.Summary, err)
			}
			if !strings.HasSuffix(targetCal, "/") {
				targetCal += "/"
			}
			act.Event.AppleHref = fmt.Sprintf("%s%s.ics", targetCal, act.Event.UID)

			mapping := &storage.EventMapping{
				AppleUID:        act.Event.UID,
				AppleHref:       act.Event.AppleHref,
				AppleETag:       newETag,
				GoogleID:        act.Event.GoogleID,
				GoogleETag:      act.Event.GoogleETag,
				Summary:         act.Event.Summary,
				BaseAppleHash:   act.Event.ComputeHash(),
				BaseGoogleHash:  act.BaseGoogleHash,
				BaseTimeHash:    act.BaseTimeHash,
				IsPrivateMasked: act.IsPrivate,
				IsImmutable:     false,
				Status:          "active",
			}
			if err := e.Store.SaveMapping(mapping); err != nil {
				return fmt.Errorf("failed to save mapping: %w", err)
			}
			_ = e.Store.RecordLog("two_way", "create_in_apple", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)

		case ActionUpdateInApple:
			if act.IsImmutable {
				return fmt.Errorf("refusing to update immutable event '%s' in Apple Calendar", act.Event.Summary)
			}
			targetCal := act.CalendarURL
			if targetCal == "" && act.Mapping != nil && act.Mapping.AppleHref != "" {
				lastSlash := strings.LastIndex(act.Mapping.AppleHref, "/")
				if lastSlash != -1 {
					targetCal = act.Mapping.AppleHref[:lastSlash+1]
				}
			}
			if targetCal == "" {
				targetCal = e.FamilyCalURL
				if targetCal == "" {
					targetCal = e.AppleCalendarURL
				}
			}
			newETag, err := e.AppleClient.PutEvent(targetCal, act.Event)
			if err != nil {
				return fmt.Errorf("failed to update Apple event '%s': %w", act.Event.Summary, err)
			}
			if act.Mapping != nil {
				act.Mapping.AppleETag = newETag
				act.Mapping.Summary = act.Event.Summary
				act.Mapping.IsPrivateMasked = act.IsPrivate
				act.Mapping.BaseAppleHash = act.BaseAppleHash
				act.Mapping.BaseGoogleHash = act.BaseGoogleHash
				act.Mapping.BaseTimeHash = act.BaseTimeHash
				_ = e.Store.SaveMapping(act.Mapping)
			}
			_ = e.Store.RecordLog("two_way", "update_in_apple", act.Event.UID, act.Event.GoogleID, act.Event.Summary, act.Reason)

		case ActionDeleteInGoogle:
			if err := e.GoogleClient.DeleteEvent(e.GoogleCalendarID, act.TargetID); err != nil {
				return fmt.Errorf("failed to delete Google event %s: %w", act.TargetID, err)
			}
			if act.Mapping != nil {
				_ = e.Store.MarkTombstone(act.Mapping.ID)
			}
			_ = e.Store.RecordLog("two_way", "delete_in_google", act.Event.UID, act.TargetID, act.Event.Summary, act.Reason)

		case ActionDeleteInApple:
			if act.IsImmutable {
				return fmt.Errorf("refusing to delete immutable event '%s' in Apple Calendar", act.Event.Summary)
			}
			targetHref := act.Event.AppleHref
			if targetHref == "" && act.Mapping != nil {
				targetHref = act.Mapping.AppleHref
			}
			if targetHref == "" {
				targetHref = fmt.Sprintf("%s%s.ics", e.FamilyCalURL, act.TargetID)
			}
			etag := act.Event.AppleETag
			if etag == "" && act.Mapping != nil {
				etag = act.Mapping.AppleETag
			}
			if err := e.AppleClient.DeleteEvent(targetHref, etag); err != nil {
				return fmt.Errorf("failed to delete Apple event %s: %w", act.TargetID, err)
			}
			if act.Mapping != nil {
				_ = e.Store.MarkTombstone(act.Mapping.ID)
			}
			_ = e.Store.RecordLog("two_way", "delete_in_apple", act.TargetID, "", act.Event.Summary, act.Reason)
		}
	}

	return nil
}

// isGoogleOriginPTEvent reports whether an event originated in Google Calendar and matches PT masking rules.
func isGoogleOriginPTEvent(gEv *models.Event) bool {
	return gEv != nil && gEv.Origin == "google" && rules.IsPTEvent(gEv)
}

// stripXPrefix removes a leading "X " or "x " marker from a Google event summary.
func stripXPrefix(summary string) string {
	s := strings.TrimSpace(summary)
	if strings.HasPrefix(s, "X ") || strings.HasPrefix(s, "x ") {
		return strings.TrimSpace(s[2:])
	}
	return summary
}

// isPrivateAppleEvent reports whether the Apple side of a mapping lives in Privat iCloud.
func (e *Engine) isPrivateAppleEvent(aEv *models.Event, m *storage.EventMapping) bool {
	if aEv != nil && aEv.AppleCalendar == "private" {
		return true
	}
	return e.PrivateCalURL != "" && m != nil && strings.HasPrefix(m.AppleHref, e.PrivateCalURL)
}

// eventStartAnchor returns the event's start instant in loc for recurrence alignment.
func eventStartAnchor(ev *models.Event, loc *time.Location) time.Time {
	if ev.IsAllDay {
		t, err := time.ParseInLocation("2006-01-02", ev.StartDate, loc)
		if err != nil {
			return time.Time{}
		}
		return t
	}
	if ev.StartDateTime.IsZero() {
		return time.Time{}
	}
	return ev.StartDateTime.In(loc)
}

// eventsEquivalent reports whether Apple and Google events represent identical synced state,
// aligning historical recurring start dates symmetrically onto the later anchor without sliding on today.
func eventsEquivalent(a, g *models.Event, m *storage.EventMapping, isPrivateCal bool, loc *time.Location) bool {
	cmpA := a.Clone()
	cmpG := g.Clone()

	if m.IsImmutable {
		cmpA.Transparency = "transparent"
		cmpG.Transparency = "transparent"
	}

	if len(cmpA.Recurrence) > 0 && len(cmpG.Recurrence) > 0 {
		aAnchor := eventStartAnchor(cmpA, loc)
		gAnchor := eventStartAnchor(cmpG, loc)
		if !aAnchor.IsZero() && !gAnchor.IsZero() {
			target := aAnchor
			if gAnchor.After(target) {
				target = gAnchor
			}
			rules.NormalizeToWindow(cmpA, target, loc)
			rules.NormalizeToWindow(cmpG, target, loc)
		}
	}

	if isPrivateCal {
		if rules.IsPrivatePrefix(cmpG.Summary) {
			cmpG.Summary = stripXPrefix(cmpG.Summary)
		}
	} else if rules.IsPrivatePrefix(cmpG.Summary) {
		rules.ApplyPrivacyMask(cmpG)
	} else if isGoogleOriginPTEvent(cmpG) {
		rules.ApplyPTMask(cmpG)
	} else if m.IsPrivateMasked {
		rules.ApplyPrivacyMask(cmpG)
	}

	return cmpA.ComputeHash() == cmpG.ComputeHash()
}

// buildGoogleUpdateFromApple projects Apple edits onto Google while preserving Google private fields
// when masked and normalizing historical recurring start dates onto the active window.
func buildGoogleUpdateFromApple(aEv, gEv *models.Event, m *storage.EventMapping, start time.Time, loc *time.Location) *models.Event {
	workingEv := gEv.Clone()
	if !m.IsPrivateMasked && !isGoogleOriginPTEvent(gEv) {
		workingEv.Summary = aEv.Summary
		workingEv.Description = aEv.Description
		workingEv.Location = aEv.Location
	}
	workingEv.IsAllDay = aEv.IsAllDay
	workingEv.StartDate = aEv.StartDate
	workingEv.EndDate = aEv.EndDate
	workingEv.StartDateTime = aEv.StartDateTime
	workingEv.EndDateTime = aEv.EndDateTime
	workingEv.Recurrence = aEv.Recurrence

	if m.IsImmutable {
		workingEv.Transparency = "transparent"
	}
	rules.NormalizeToWindow(workingEv, start, loc)
	return workingEv
}

// buildAppleUpdateFromGoogle projects Google edits onto Apple, preserving unmasked titles in
// Privat iCloud (stripping "X ") and applying full privacy/PT masking in the shared Hjemme calendar.
func buildAppleUpdateFromGoogle(gEv *models.Event, m *storage.EventMapping, isPrivateCal bool) (*models.Event, bool) {
	workingEv := gEv.Clone()
	isPrivate := rules.IsPrivatePrefix(gEv.Summary)
	isPT := isGoogleOriginPTEvent(gEv)
	if isPrivateCal {
		if isPrivate {
			workingEv.Summary = stripXPrefix(gEv.Summary)
		}
	} else if isPrivate {
		rules.ApplyPrivacyMask(workingEv)
	} else if isPT {
		rules.ApplyPTMask(workingEv)
	} else if m.IsPrivateMasked {
		rules.ApplyPrivacyMask(workingEv)
	}
	workingEv.UID = m.AppleUID
	workingEv.AppleHref = m.AppleHref
	workingEv.AppleETag = m.AppleETag
	return workingEv, isPrivate || (!isPrivateCal && isPT) || m.IsPrivateMasked
}
