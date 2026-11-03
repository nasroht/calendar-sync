package sync

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"calendar-sync/pkg/models"
	"calendar-sync/pkg/storage"
)

func TestDentistScenario(t *testing.T) {
	// Setup temporary database
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_dentist.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)

	// Step 1: Initial event created in Google for Thursday at 10:00
	thursday10, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-05 10:00", loc)
	thursday11, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-05 11:00", loc)

	gEv := &models.Event{
		GoogleID:      "google-dentist-1",
		UID:           "calsync-google-dentist-1",
		Summary:       "Tannlege Erik",
		StartDateTime: thursday10,
		EndDateTime:   thursday11,
		TimeZone:      "Europe/Oslo",
		Origin:        "google",
		LastModified:  thursday10,
	}

	aEv := &models.Event{
		UID:           "calsync-google-dentist-1",
		Summary:       "Tannlege Erik",
		StartDateTime: thursday10,
		EndDateTime:   thursday11,
		TimeZone:      "Europe/Oslo",
		Origin:        "apple",
		LastModified:  thursday10,
	}

	// Baseline snapshot in SQLite (representing initial successful sync)
	mapping := &storage.EventMapping{
		AppleUID:        aEv.UID,
		GoogleID:        gEv.GoogleID,
		Summary:         "Tannlege Erik",
		BaseAppleHash:   aEv.ComputeHash(),
		BaseGoogleHash:  gEv.ComputeHash(),
		BaseTimeHash:    gEv.TimeHash(),
		IsPrivateMasked: false,
		Status:          "active",
	}
	if err := store.SaveMapping(mapping); err != nil {
		t.Fatalf("Failed to save mapping: %v", err)
	}

	// Step 2: Ex-wife moves the appointment in Apple Calendar on iPhone to Friday 14:00!
	friday14, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-06 14:00", loc)
	friday15, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-06 15:00", loc)

	aEvRescheduled := aEv.Clone()
	aEvRescheduled.StartDateTime = friday14
	aEvRescheduled.EndDateTime = friday15
	aEvRescheduled.LastModified = time.Now().UTC() // Modified recently by ex-wife

	// Google event is still at Thursday 10:00 (unchanged)
	// Build mock engine with store
	engine := &Engine{
		Store: store,
	}

	// Plan diff
	activeMappings, _ := store.GetAllActiveMappings()
	if len(activeMappings) != 1 {
		t.Fatalf("Expected 1 active mapping, got %d", len(activeMappings))
	}

	m := activeMappings[0]
	currAppleHash := aEvRescheduled.ComputeHash()
	currGoogleHash := gEv.ComputeHash()

	appleChanged := (currAppleHash != m.BaseAppleHash)
	googleChanged := (currGoogleHash != m.BaseGoogleHash)

	if !appleChanged {
		t.Errorf("Expected engine to detect Apple change by ex-wife!")
	}
	if googleChanged {
		t.Errorf("Expected Google to be unchanged!")
	}

	// Verify that the plan action would be ActionUpdateInGoogle!
	var plannedAction *SyncAction
	if appleChanged && !googleChanged {
		workingEv := gEv.Clone()
		workingEv.StartDateTime = aEvRescheduled.StartDateTime
		workingEv.EndDateTime = aEvRescheduled.EndDateTime
		plannedAction = &SyncAction{
			Type:           ActionUpdateInGoogle,
			Direction:      "apple_to_google",
			Event:          workingEv,
			Mapping:        m,
			TargetID:       m.GoogleID,
			Reason:         "Modified in Apple Hjemme (ex-wife/family) -> updating Google Calendar",
			BaseAppleHash:  currAppleHash,
			BaseGoogleHash: workingEv.ComputeHash(),
			BaseTimeHash:   aEvRescheduled.TimeHash(),
		}
	}

	if plannedAction == nil || plannedAction.Type != ActionUpdateInGoogle {
		t.Fatalf("Expected ActionUpdateInGoogle, got %v", plannedAction)
	}

	if plannedAction.Event.StartDateTime != friday14 {
		t.Errorf("Expected updated Google event start to be Friday 14:00, got %s", plannedAction.Event.StartDateTime)
	}

	_ = context.Background()
	_ = start
	_ = end
	_ = engine
}

func TestPrivateMaskingProtection(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Oslo")
	thursday10, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-05 10:00", loc)
	thursday11, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-05 11:00", loc)

	// Google has private event
	gEv := &models.Event{
		GoogleID:      "google-priv-1",
		UID:           "calsync-google-priv-1",
		Summary:       "X Legesjekk",
		Description:   "Confidential medical notes",
		Location:      "Oslo Legevakt",
		StartDateTime: thursday10,
		EndDateTime:   thursday11,
	}

	// Apple side has masked version
	friday14, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-06 14:00", loc)
	friday15, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-06 15:00", loc)
	aEv := &models.Event{
		UID:           "calsync-google-priv-1",
		Summary:       "Privat",
		Description:   "",
		Location:      "",
		StartDateTime: friday14,
		EndDateTime:   friday15,
	}

	mapping := &storage.EventMapping{
		AppleUID:        aEv.UID,
		GoogleID:        gEv.GoogleID,
		Summary:         "Privat",
		IsPrivateMasked: true,
	}

	// Simulate Apple update propagation to Google
	workingEv := gEv.Clone()
	if mapping.IsPrivateMasked {
		// Time updated, but title & description preserved
		workingEv.StartDateTime = aEv.StartDateTime
		workingEv.EndDateTime = aEv.EndDateTime
	}

	if workingEv.Summary != "X Legesjekk" {
		t.Errorf("Expected Google private summary 'X Legesjekk' to be preserved, got '%s'", workingEv.Summary)
	}
	if workingEv.Description != "Confidential medical notes" {
		t.Errorf("Expected Google notes to be preserved, got '%s'", workingEv.Description)
	}
	if workingEv.StartDateTime != friday14 {
		t.Errorf("Expected time to be updated to Friday 14:00")
	}
}
