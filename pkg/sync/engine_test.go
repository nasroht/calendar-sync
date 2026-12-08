package sync

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"calendar-sync/pkg/models"
	"calendar-sync/pkg/storage"
)

// In-Memory Mock Calendars for testing
type MockAppleCalendar struct {
	Events map[string]*models.Event // keyed by UID
}

func NewMockApple() *MockAppleCalendar {
	return &MockAppleCalendar{Events: make(map[string]*models.Event)}
}

func (m *MockAppleCalendar) FetchEvents(calendarHref string, start, end time.Time) ([]*models.Event, error) {
	var res []*models.Event
	for _, ev := range m.Events {
		if calendarHref != "" && ev.AppleHref != "" {
			if !strings.HasPrefix(ev.AppleHref, calendarHref) && !strings.Contains(ev.AppleHref, calendarHref) {
				continue
			}
		}
		res = append(res, ev.Clone())
	}
	return res, nil
}

func (m *MockAppleCalendar) PutEvent(calendarHref string, ev *models.Event) (string, error) {
	c := ev.Clone()
	c.AppleETag = fmt.Sprintf("apple-etag-%d", time.Now().UnixNano())
	c.ETag = c.AppleETag
	if c.AppleHref == "" {
		if !strings.HasSuffix(calendarHref, "/") {
			calendarHref += "/"
		}
		c.AppleHref = calendarHref + c.UID + ".ics"
	}
	m.Events[c.UID] = c
	return c.AppleETag, nil
}

func (m *MockAppleCalendar) DeleteEvent(eventHref string, etag string) error {
	for uid, ev := range m.Events {
		if ev.AppleHref == eventHref || strings.Contains(eventHref, uid) {
			delete(m.Events, uid)
			return nil
		}
	}
	return nil
}

type MockGoogleCalendar struct {
	Events map[string]*models.Event // keyed by GoogleID
}

func NewMockGoogle() *MockGoogleCalendar {
	return &MockGoogleCalendar{Events: make(map[string]*models.Event)}
}

func (m *MockGoogleCalendar) ListEvents(calendarID string, start, end time.Time) ([]*models.Event, error) {
	var res []*models.Event
	for _, ev := range m.Events {
		res = append(res, ev.Clone())
	}
	return res, nil
}

func (m *MockGoogleCalendar) InsertEvent(calendarID string, ev *models.Event) (string, string, error) {
	c := ev.Clone()
	if c.GoogleID == "" {
		c.GoogleID = fmt.Sprintf("gid-%d", len(m.Events)+1)
	}
	c.GoogleETag = fmt.Sprintf("google-etag-%d", time.Now().UnixNano())
	c.ETag = c.GoogleETag
	m.Events[c.GoogleID] = c
	return c.GoogleID, c.GoogleETag, nil
}

func (m *MockGoogleCalendar) UpdateEvent(calendarID, googleID string, ev *models.Event) (string, error) {
	c := ev.Clone()
	c.GoogleID = googleID
	c.GoogleETag = fmt.Sprintf("google-etag-%d", time.Now().UnixNano())
	c.ETag = c.GoogleETag
	m.Events[googleID] = c
	return c.GoogleETag, nil
}

func (m *MockGoogleCalendar) DeleteEvent(calendarID, googleID string) error {
	delete(m.Events, googleID)
	return nil
}

func TestOfflineBatchBurst_EndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_burst.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()

	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	// =========================================================================
	// Initial State: 4 events exist in both calendars and are in sync
	// =========================================================================
	baseTime := time.Date(2026, 11, 5, 10, 0, 0, 0, loc)

	for i := 1; i <= 4; i++ {
		uid := fmt.Sprintf("event-uid-%d", i)
		gid := fmt.Sprintf("google-id-%d", i)
		summary := fmt.Sprintf("Meeting %d", i)

		st := baseTime.AddDate(0, 0, i)
		et := st.Add(1 * time.Hour)

		aEv := &models.Event{
			UID:           uid,
			AppleHref:     fmt.Sprintf("/calendars/hjemme/%s.ics", uid),
			AppleETag:     "init-etag",
			Summary:       summary,
			StartDateTime: st,
			EndDateTime:   et,
			TimeZone:      "Europe/Oslo",
			Origin:        "apple",
			LastModified:  baseTime,
		}
		gEv := &models.Event{
			GoogleID:      gid,
			GoogleETag:    "init-etag",
			UID:           uid,
			Summary:       summary,
			StartDateTime: st,
			EndDateTime:   et,
			TimeZone:      "Europe/Oslo",
			Origin:        "apple",
			LastModified:  baseTime,
		}

		mockApple.Events[uid] = aEv
		mockGoogle.Events[gid] = gEv

		_ = store.SaveMapping(&storage.EventMapping{
			AppleUID:       uid,
			AppleHref:      aEv.AppleHref,
			AppleETag:      aEv.AppleETag,
			GoogleID:       gid,
			GoogleETag:     gEv.GoogleETag,
			Summary:        summary,
			BaseAppleHash:  aEv.ComputeHash(),
			BaseGoogleHash: gEv.ComputeHash(),
			BaseTimeHash:   gEv.TimeHash(),
			Status:         "active",
		})
	}

	// =========================================================================
	// Simulated Offline Chaos (many things happen before sync runs):
	// 1. Event 1: untouched.
	// 2. Event 2: Ex-wife moves Meeting 2 in Apple Calendar from 10:00 to 14:00.
	// 3. Event 3: Thor moves Meeting 3 in Google Calendar from 10:00 to 16:00.
	// 4. Event 4: Ex-wife deletes Meeting 4 in Apple Calendar.
	// 5. Event 5: Thor adds a BRAND NEW private appointment "X Dentist" in Google Calendar.
	// =========================================================================

	// Event 2 moved in Apple
	mockApple.Events["event-uid-2"].StartDateTime = baseTime.AddDate(0, 0, 2).Add(4 * time.Hour)
	mockApple.Events["event-uid-2"].EndDateTime = mockApple.Events["event-uid-2"].StartDateTime.Add(1 * time.Hour)
	mockApple.Events["event-uid-2"].LastModified = baseTime.Add(2 * time.Hour)

	// Event 3 moved in Google
	mockGoogle.Events["google-id-3"].StartDateTime = baseTime.AddDate(0, 0, 3).Add(6 * time.Hour)
	mockGoogle.Events["google-id-3"].EndDateTime = mockGoogle.Events["google-id-3"].StartDateTime.Add(1 * time.Hour)
	mockGoogle.Events["google-id-3"].LastModified = baseTime.Add(2 * time.Hour)

	// Event 4 deleted in Apple
	delete(mockApple.Events, "event-uid-4")

	// Event 5 created in Google (Private)
	ev5Start := baseTime.AddDate(0, 0, 7)
	ev5 := &models.Event{
		GoogleID:      "google-id-5",
		Summary:       "X Dentist",
		Description:   "Secret dental notes",
		Location:      "Oslo Tannlege",
		StartDateTime: ev5Start,
		EndDateTime:   ev5Start.Add(1 * time.Hour),
		TimeZone:      "Europe/Oslo",
		Origin:        "google",
		LastModified:  baseTime.Add(3 * time.Hour),
	}
	mockGoogle.Events["google-id-5"] = ev5

	// Run Plan
	plan, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	actionTypes := make(map[ActionType]int)
	for _, a := range plan.Actions {
		actionTypes[a.Type]++
	}

	// Verify the 3-Way Merge decisions
	if actionTypes[ActionSkip] != 1 {
		t.Errorf("Expected 1 ActionSkip (Event 1 unchanged), got %d", actionTypes[ActionSkip])
	}
	if actionTypes[ActionUpdateInGoogle] != 1 {
		t.Errorf("Expected 1 ActionUpdateInGoogle (Event 2 rescheduled by ex-wife), got %d", actionTypes[ActionUpdateInGoogle])
	}
	if actionTypes[ActionUpdateInApple] != 1 {
		t.Errorf("Expected 1 ActionUpdateInApple (Event 3 moved by Thor), got %d", actionTypes[ActionUpdateInApple])
	}
	if actionTypes[ActionDeleteInGoogle] != 1 {
		t.Errorf("Expected 1 ActionDeleteInGoogle (Event 4 deleted by ex-wife), got %d", actionTypes[ActionDeleteInGoogle])
	}
	if actionTypes[ActionCreateInApple] != 1 {
		t.Errorf("Expected 1 ActionCreateInApple (Event 5 created by Thor), got %d", actionTypes[ActionCreateInApple])
	}

	// Execute Plan
	if err := engine.Execute(ctx, plan, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify side effects
	// Event 4 must be deleted from Google
	if _, exists := mockGoogle.Events["google-id-4"]; exists {
		t.Errorf("Expected Event 4 to be deleted in Google")
	}

	// Event 5 must be in Apple, but masked to "Privat"
	appleEv5 := mockApple.Events["calsync-google-id-5"]
	if appleEv5 == nil {
		t.Fatalf("Expected Event 5 to be created in Apple")
	}
	if appleEv5.Summary != "Privat" {
		t.Errorf("Expected Event 5 summary in Apple to be 'Privat', got '%s'", appleEv5.Summary)
	}
	if appleEv5.Description != "" || appleEv5.Location != "" {
		t.Errorf("Expected Event 5 notes/location in Apple to be wiped clean")
	}

	// Google Event 5 must still have unmasked "X Dentist"
	if mockGoogle.Events["google-id-5"].Summary != "X Dentist" {
		t.Errorf("Expected Google Event 5 title to remain 'X Dentist'")
	}

	// =========================================================================
	// PROVE STEADY STATE / ZERO ECHO LOOPS:
	// Run Plan a 2nd time immediately!
	// Everything must now be in sync (0 creates, 0 updates, 0 deletes, all skip)
	// =========================================================================
	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan 2 error: %v", err)
	}

	for _, a := range plan2.Actions {
		if a.Type != ActionSkip {
			t.Errorf("Expected all actions in Plan 2 to be ActionSkip, found %s on '%s'", a.Type, a.Event.Summary)
		}
	}
}

func TestAntiZombie_RecreationWithSameTitle(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_zombie.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	// 1. Initial event "Fotballtrening" exists and gets deleted
	oldUID := "apple-fotball-old"
	oldGID := "google-fotball-old"

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID: oldUID,
		GoogleID: oldGID,
		Summary:  "Fotballtrening",
		Status:   "active",
	})

	// Ex-wife deleted it from Apple
	mockGoogle.Events[oldGID] = &models.Event{
		GoogleID:      oldGID,
		Summary:       "Fotballtrening",
		StartDateTime: start.AddDate(0, 0, 5),
		EndDateTime:   start.AddDate(0, 0, 5).Add(1 * time.Hour),
		Origin:        "apple",
	}

	plan1, _ := engine.Plan(ctx, start, end, loc)
	_ = engine.Execute(ctx, plan1, false)

	// Tombstone should now exist
	tomb, err := store.GetTombstoneByAppleUID(oldUID)
	if err != nil || tomb == nil {
		t.Fatalf("Expected tombstone for oldUID, got %v", tomb)
	}

	// 2. Later, a BRAND NEW event with the same title "Fotballtrening" is created in Apple
	newUID := "apple-fotball-new"
	mockApple.Events[newUID] = &models.Event{
		UID:           newUID,
		Summary:       "Fotballtrening",
		StartDateTime: start.AddDate(0, 0, 10),
		EndDateTime:   start.AddDate(0, 0, 10).Add(1 * time.Hour),
		Origin:        "apple",
	}

	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan 2 error: %v", err)
	}

	foundCreate := false
	for _, a := range plan2.Actions {
		if a.Type == ActionCreateInGoogle && a.Event.UID == newUID {
			foundCreate = true
		}
	}

	if !foundCreate {
		t.Errorf("Expected brand new event with same title to be created in Google without zombie conflict")
	}
}

func TestConcurrentConflict_LastWriteWins(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_conflict.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	baseTime := time.Date(2026, 11, 10, 12, 0, 0, 0, loc)
	uid := "conflict-uid"
	gid := "conflict-gid"

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       uid,
		GoogleID:       gid,
		Summary:        "Parent meeting",
		BaseAppleHash:  "old-apple-hash",
		BaseGoogleHash: "old-google-hash",
		Status:         "active",
	})

	// Apple moved it at 10:00 UTC
	appleEditTime := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	mockApple.Events[uid] = &models.Event{
		UID:           uid,
		Summary:       "Parent meeting (Apple Version)",
		StartDateTime: baseTime.Add(1 * time.Hour),
		EndDateTime:   baseTime.Add(2 * time.Hour),
		LastModified:  appleEditTime,
		Origin:        "apple",
	}

	// Google moved it at 10:30 UTC (Google is newer!)
	googleEditTime := time.Date(2026, 11, 3, 10, 30, 0, 0, time.UTC)
	mockGoogle.Events[gid] = &models.Event{
		GoogleID:      gid,
		Summary:       "Parent meeting (Google Version)",
		StartDateTime: baseTime.Add(3 * time.Hour),
		EndDateTime:   baseTime.Add(4 * time.Hour),
		LastModified:  googleEditTime,
		Origin:        "google",
	}

	plan, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	// Google is newer -> Google should win, updating Apple
	var chosenAction *SyncAction
	for _, a := range plan.Actions {
		if a.Mapping != nil && a.Mapping.AppleUID == uid {
			chosenAction = a
		}
	}

	if chosenAction == nil || chosenAction.Type != ActionUpdateInApple {
		t.Fatalf("Expected ActionUpdateInApple (Google LWW), got %v", chosenAction)
	}
}

func TestKidCustodyImmunity(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_custody.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	// Custody event
	uid := "custody-tk-uid"
	gid := "custody-tk-gid"
	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:    uid,
		GoogleID:    gid,
		Summary:     "Guttene til TK",
		IsImmutable: true,
		Status:      "active",
	})

	// Suppose Google deleted it
	mockApple.Events[uid] = &models.Event{
		UID:       uid,
		Summary:   "Guttene til TK",
		IsAllDay:  true,
		StartDate: "2026-11-02",
		EndDate:   "2026-11-10",
		Origin:    "apple",
	}

	plan, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	// Engine must NOT delete custody from Apple
	for _, a := range plan.Actions {
		if a.Type == ActionDeleteInApple && a.Event.UID == uid {
			t.Errorf("CRITICAL VIOLATION: Engine attempted to delete immutable custody schedule in Apple!")
		}
	}
}

func TestEventMoved_AppleToGoogle(t *testing.T) {
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	uid := "uid-dentist"
	gid := "gid-dentist"
	t1 := time.Date(2026, 11, 10, 10, 0, 0, 0, loc)
	t2 := t1.Add(1 * time.Hour)

	aEv := &models.Event{
		UID:           uid,
		AppleHref:     "/calendars/hjemme/" + uid + ".ics",
		Summary:       "Dentist Appointment",
		StartDateTime: t1,
		EndDateTime:   t2,
		Origin:        "apple",
		LastModified:  t1,
	}
	gEv := &models.Event{
		GoogleID:      gid,
		UID:           uid,
		Summary:       "Dentist Appointment",
		StartDateTime: t1,
		EndDateTime:   t2,
		Origin:        "apple",
		LastModified:  t1,
	}

	mockApple.Events[uid] = aEv
	mockGoogle.Events[gid] = gEv

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       uid,
		AppleHref:      aEv.AppleHref,
		GoogleID:       gid,
		Summary:        "Dentist Appointment",
		BaseAppleHash:  aEv.ComputeHash(),
		BaseGoogleHash: gEv.ComputeHash(),
		BaseTimeHash:   gEv.TimeHash(),
		Status:         "active",
	})

	// Ex-wife moves appointment to 14:00 on Apple
	tMoved := time.Date(2026, 11, 10, 14, 0, 0, 0, loc)
	mockApple.Events[uid].StartDateTime = tMoved
	mockApple.Events[uid].EndDateTime = tMoved.Add(1 * time.Hour)
	mockApple.Events[uid].LastModified = t1.Add(2 * time.Hour)

	// Plan 1: Should detect move in Apple -> update Google
	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan1.Actions) != 1 || plan1.Actions[0].Type != ActionUpdateInGoogle {
		t.Fatalf("Expected 1 ActionUpdateInGoogle, got %+v", plan1.Actions)
	}

	// Execute Plan 1
	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify Google has new time
	if !mockGoogle.Events[gid].StartDateTime.Equal(tMoved) {
		t.Errorf("Expected Google event start time to be %v, got %v", tMoved, mockGoogle.Events[gid].StartDateTime)
	}

	// Plan 2: Immediate steady-state check
	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan 2 error: %v", err)
	}
	if len(plan2.Actions) != 1 || plan2.Actions[0].Type != ActionSkip {
		t.Fatalf("Expected 1 ActionSkip on steady state, got %+v", plan2.Actions)
	}
}

func TestEventMoved_GoogleToApple(t *testing.T) {
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	uid := "uid-training"
	gid := "gid-training"
	t1 := time.Date(2026, 11, 12, 18, 0, 0, 0, loc)
	t2 := t1.Add(1 * time.Hour)

	aEv := &models.Event{
		UID:           uid,
		AppleHref:     "/calendars/hjemme/" + uid + ".ics",
		Summary:       "CrossFit / PT",
		StartDateTime: t1,
		EndDateTime:   t2,
		Origin:        "google",
		LastModified:  t1,
	}
	gEv := &models.Event{
		GoogleID:      gid,
		UID:           uid,
		Summary:       "CrossFit / PT",
		StartDateTime: t1,
		EndDateTime:   t2,
		Origin:        "google",
		LastModified:  t1,
	}

	mockApple.Events[uid] = aEv
	mockGoogle.Events[gid] = gEv

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       uid,
		AppleHref:      aEv.AppleHref,
		GoogleID:       gid,
		Summary:        "CrossFit / PT",
		BaseAppleHash:  aEv.ComputeHash(),
		BaseGoogleHash: gEv.ComputeHash(),
		BaseTimeHash:   gEv.TimeHash(),
		Status:         "active",
	})

	// Thor moves training on Google Calendar from 18:00 to 19:30
	tMoved := time.Date(2026, 11, 12, 19, 30, 0, 0, loc)
	mockGoogle.Events[gid].StartDateTime = tMoved
	mockGoogle.Events[gid].EndDateTime = tMoved.Add(1 * time.Hour)
	mockGoogle.Events[gid].LastModified = t1.Add(3 * time.Hour)

	// Plan 1: Should detect move in Google -> update Apple
	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan1.Actions) != 1 || plan1.Actions[0].Type != ActionUpdateInApple {
		t.Fatalf("Expected 1 ActionUpdateInApple, got %+v", plan1.Actions)
	}

	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify Apple has new time
	if !mockApple.Events[uid].StartDateTime.Equal(tMoved) {
		t.Errorf("Expected Apple event start time to be %v, got %v", tMoved, mockApple.Events[uid].StartDateTime)
	}

	// Steady-state check
	plan2, _ := engine.Plan(ctx, start, end, loc)
	if len(plan2.Actions) != 1 || plan2.Actions[0].Type != ActionSkip {
		t.Fatalf("Expected 1 ActionSkip on steady state, got %+v", plan2.Actions)
	}
}

func TestEventDeleted_AppleToGoogle_WithTombstone(t *testing.T) {
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	uid := "uid-dinner"
	gid := "gid-dinner"
	t1 := time.Date(2026, 11, 15, 19, 0, 0, 0, loc)

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       uid,
		GoogleID:       gid,
		Summary:        "Family Dinner",
		BaseAppleHash:  "apple-hash",
		BaseGoogleHash: "google-hash",
		Status:         "active",
	})

	// Only exists in Google; deleted in Apple!
	mockGoogle.Events[gid] = &models.Event{
		GoogleID:      gid,
		UID:           uid,
		Summary:       "Family Dinner",
		StartDateTime: t1,
		EndDateTime:   t1.Add(2 * time.Hour),
		Origin:        "apple",
	}

	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan1.Actions) != 1 || plan1.Actions[0].Type != ActionDeleteInGoogle {
		t.Fatalf("Expected 1 ActionDeleteInGoogle, got %+v", plan1.Actions)
	}

	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify Google event is gone
	if _, exists := mockGoogle.Events[gid]; exists {
		t.Errorf("Expected Google event %s to be deleted", gid)
	}

	// Verify tombstone is saved in DB
	tomb, err := store.GetTombstoneByAppleUID(uid)
	if err != nil || tomb == nil {
		t.Fatalf("Expected tombstone for %s, got %v", uid, tomb)
	}

	// Steady-state check: Plan 2 should produce NO actions
	plan2, _ := engine.Plan(ctx, start, end, loc)
	if len(plan2.Actions) != 0 {
		t.Fatalf("Expected 0 actions after tombstone, got %d actions", len(plan2.Actions))
	}
}

func TestDeleteAndRecreateBeforeSync(t *testing.T) {
	// Scenario: Event A is deleted, and a NEW Event B is created in that same slot BEFORE sync runs
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	timeSlot := time.Date(2026, 11, 20, 10, 0, 0, 0, loc)

	// Previously synced Event 1
	oldUID := "uid-gym-old"
	oldGID := "gid-gym-old"
	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       oldUID,
		GoogleID:       oldGID,
		Summary:        "Morning Gym",
		BaseAppleHash:  "old-hash",
		BaseGoogleHash: "old-hash",
		Status:         "active",
	})
	mockGoogle.Events[oldGID] = &models.Event{
		GoogleID:      oldGID,
		UID:           oldUID,
		Summary:       "Morning Gym",
		StartDateTime: timeSlot,
		EndDateTime:   timeSlot.Add(1 * time.Hour),
		Origin:        "apple",
	}

	// Ex-wife deleted oldUID and created newUID with a new coach in the EXACT same time slot before sync!
	newUID := "uid-gym-new"
	mockApple.Events[newUID] = &models.Event{
		UID:           newUID,
		Summary:       "Morning Gym (Coach Alex)",
		StartDateTime: timeSlot,
		EndDateTime:   timeSlot.Add(1 * time.Hour),
		Origin:        "apple",
	}

	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	// Plan should contain TWO distinct actions:
	// 1. Delete oldGID from Google
	// 2. Create newUID in Google
	var hasDelete, hasCreate bool
	for _, a := range plan1.Actions {
		if a.Type == ActionDeleteInGoogle && a.TargetID == oldGID {
			hasDelete = true
		}
		if a.Type == ActionCreateInGoogle && a.Event.UID == newUID {
			hasCreate = true
		}
	}

	if !hasDelete || !hasCreate {
		t.Fatalf("Expected both ActionDeleteInGoogle(old) and ActionCreateInGoogle(new), got %+v", plan1.Actions)
	}

	// Execute Plan
	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify Google has deleted old and created new
	if _, exists := mockGoogle.Events[oldGID]; exists {
		t.Errorf("Old event should be deleted from Google")
	}

	var foundNewInGoogle bool
	for _, ev := range mockGoogle.Events {
		if ev.Summary == "Morning Gym (Coach Alex)" {
			foundNewInGoogle = true
			break
		}
	}
	if !foundNewInGoogle {
		t.Errorf("New event should be created in Google")
	}

	// Plan 2: Steady state
	plan2, _ := engine.Plan(ctx, start, end, loc)
	for _, a := range plan2.Actions {
		if a.Type != ActionSkip {
			t.Errorf("Expected ActionSkip in steady state, got %v", a.Type)
		}
	}
}

func TestRapidEditsBeforeSync_Collapsed(t *testing.T) {
	// Scenario: Event is modified multiple times offline before sync runs
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	uid := "uid-offline-series"
	gid := "gid-offline-series"
	t1 := time.Date(2026, 11, 22, 9, 0, 0, 0, loc)

	aEv := &models.Event{
		UID:           uid,
		Summary:       "Original Title",
		StartDateTime: t1,
		EndDateTime:   t1.Add(1 * time.Hour),
		Origin:        "apple",
		LastModified:  t1,
	}
	gEv := &models.Event{
		GoogleID:      gid,
		UID:           uid,
		Summary:       "Original Title",
		StartDateTime: t1,
		EndDateTime:   t1.Add(1 * time.Hour),
		Origin:        "apple",
		LastModified:  t1,
	}

	mockApple.Events[uid] = aEv
	mockGoogle.Events[gid] = gEv

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:       uid,
		GoogleID:       gid,
		Summary:        "Original Title",
		BaseAppleHash:  aEv.ComputeHash(),
		BaseGoogleHash: gEv.ComputeHash(),
		BaseTimeHash:   gEv.TimeHash(),
		Status:         "active",
	})

	// User offline on Android edits 3 times:
	// 9:00 -> 11:00 -> 14:00, and renames to "Final Strategic Meeting"
	tFinal := time.Date(2026, 11, 22, 14, 0, 0, 0, loc)
	mockGoogle.Events[gid].StartDateTime = tFinal
	mockGoogle.Events[gid].EndDateTime = tFinal.Add(2 * time.Hour)
	mockGoogle.Events[gid].Summary = "Final Strategic Meeting"
	mockGoogle.Events[gid].LastModified = t1.Add(5 * time.Hour)

	// Sync runs: all intermediate edits collapse into ONE action with final state
	plan, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan.Actions) != 1 || plan.Actions[0].Type != ActionUpdateInApple {
		t.Fatalf("Expected exactly 1 ActionUpdateInApple, got %+v", plan.Actions)
	}

	if plan.Actions[0].Event.Summary != "Final Strategic Meeting" {
		t.Errorf("Expected summary to be 'Final Strategic Meeting', got %s", plan.Actions[0].Event.Summary)
	}

	_ = engine.Execute(ctx, plan, false)

	// Steady state
	plan2, _ := engine.Plan(ctx, start, end, loc)
	if len(plan2.Actions) != 1 || plan2.Actions[0].Type != ActionSkip {
		t.Fatalf("Expected ActionSkip in steady state, got %+v", plan2.Actions)
	}
}

func TestPrivateMasked_AppleRescheduled_PreservesGoogleTitle(t *testing.T) {
	// Scenario: Private event "X Therapy" on Google masked to "Privat" on Apple.
	// Ex-wife moves it in Apple; Google must get new time while KEEPING "X Therapy"!
	tmpDir := t.TempDir()
	store, _ := storage.NewStore(filepath.Join(tmpDir, "test.db"))
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	uid := "uid-priv-1"
	gid := "gid-priv-1"
	t1 := time.Date(2026, 11, 25, 12, 0, 0, 0, loc)

	aEv := &models.Event{
		UID:           uid,
		Summary:       "Privat",
		StartDateTime: t1,
		EndDateTime:   t1.Add(1 * time.Hour),
		Origin:        "google",
		LastModified:  t1,
	}
	gEv := &models.Event{
		GoogleID:      gid,
		UID:           uid,
		Summary:       "X Therapy Session",
		Description:   "Confidential therapy notes",
		Location:      "Clinic 4",
		StartDateTime: t1,
		EndDateTime:   t1.Add(1 * time.Hour),
		Origin:        "google",
		LastModified:  t1,
	}

	mockApple.Events[uid] = aEv
	mockGoogle.Events[gid] = gEv

	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:        uid,
		GoogleID:        gid,
		Summary:         "X Therapy Session",
		IsPrivateMasked: true,
		BaseAppleHash:   aEv.ComputeHash(),
		BaseGoogleHash:  gEv.ComputeHash(),
		BaseTimeHash:    gEv.TimeHash(),
		Status:          "active",
	})

	// Ex-wife reschedules in Apple to 16:00
	tMoved := time.Date(2026, 11, 25, 16, 0, 0, 0, loc)
	mockApple.Events[uid].StartDateTime = tMoved
	mockApple.Events[uid].EndDateTime = tMoved.Add(1 * time.Hour)
	mockApple.Events[uid].LastModified = t1.Add(2 * time.Hour)

	plan, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan.Actions) != 1 || plan.Actions[0].Type != ActionUpdateInGoogle {
		t.Fatalf("Expected 1 ActionUpdateInGoogle, got %+v", plan.Actions)
	}

	// Verify action preserves Google's unmasked title!
	if plan.Actions[0].Event.Summary != "X Therapy Session" {
		t.Errorf("Expected Google summary to remain 'X Therapy Session', got '%s'", plan.Actions[0].Event.Summary)
	}

	_ = engine.Execute(ctx, plan, false)

	// Google event should have new time AND original summary
	finalG := mockGoogle.Events[gid]
	if !finalG.StartDateTime.Equal(tMoved) {
		t.Errorf("Expected Google start time %v, got %v", tMoved, finalG.StartDateTime)
	}
	if finalG.Summary != "X Therapy Session" {
		t.Errorf("Expected Google summary 'X Therapy Session', got '%s'", finalG.Summary)
	}

	// Steady state check
	plan2, _ := engine.Plan(ctx, start, end, loc)
	if len(plan2.Actions) != 1 || plan2.Actions[0].Type != ActionSkip {
		t.Fatalf("Expected ActionSkip in steady state, got %+v", plan2.Actions)
	}
}

func TestDatabaseLoss_SelfHealingRecovery(t *testing.T) {
	// Scenario: SQLite database calsync.db is completely lost or deleted.
	// When a new sync runs against a clean/empty SQLite database:
	// 1. It must NOT create duplicate events in Google or Apple.
	// 2. It must re-adopt existing linked events via extended properties & CalDAV tags.
	// 3. It must re-populate the new SQLite baseline mappings automatically.
	tmpDir := t.TempDir()
	dbPath1 := filepath.Join(tmpDir, "store1.db")
	store1, err := storage.NewStore(dbPath1)
	if err != nil {
		t.Fatalf("Failed to create store1: %v", err)
	}

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine1 := NewEngine(mockApple, mockGoogle, store1, "/calendars/hjemme/", "primary")

	// 1. Apple event "Erik Gitar"
	appleUID := "apple-erik-gitar"
	mockApple.Events[appleUID] = &models.Event{
		UID:           appleUID,
		AppleHref:     "/calendars/hjemme/" + appleUID + ".ics",
		Summary:       "Erik Gitar",
		StartDateTime: start.AddDate(0, 0, 3).Add(17 * time.Hour),
		EndDateTime:   start.AddDate(0, 0, 3).Add(18 * time.Hour),
		Origin:        "apple",
	}

	// 2. Google event "CrossFit Morning"
	googleID := "google-crossfit-morning"
	mockGoogle.Events[googleID] = &models.Event{
		GoogleID:      googleID,
		Summary:       "CrossFit Morning",
		StartDateTime: start.AddDate(0, 0, 4).Add(6 * time.Hour),
		EndDateTime:   start.AddDate(0, 0, 4).Add(7 * time.Hour),
		Origin:        "google",
	}

	// Initial sync with Store 1
	plan1, err := engine1.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan 1 error: %v", err)
	}
	if err := engine1.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute 1 error: %v", err)
	}

	// Tag Google event with calsync_apple_uid to simulate Google ExtendedProperties
	for gid, ev := range mockGoogle.Events {
		if ev.Summary == "Erik Gitar" {
			ev.UID = appleUID
			ev.Origin = "apple"
			mockGoogle.Events[gid] = ev
		}
	}

	// Tag Apple event with calsync-<googleID> and X-CALSYNC-ORIGIN
	for uid, ev := range mockApple.Events {
		if ev.Summary == "CrossFit Morning" {
			ev.GoogleID = googleID
			ev.Origin = "google"
			mockApple.Events[uid] = ev
		}
	}

	// Verify both calendars have 2 events
	if len(mockApple.Events) != 2 || len(mockGoogle.Events) != 2 {
		t.Fatalf("Expected 2 events in each calendar, got Apple: %d, Google: %d",
			len(mockApple.Events), len(mockGoogle.Events))
	}

	// =========================================================================
	// SIMULATE CATASTROPHIC SQLITE LOSS:
	// store1 is closed, deleted, and replaced by a completely empty store2!
	// =========================================================================
	store1.Close()

	dbPath2 := filepath.Join(tmpDir, "store2_fresh.db")
	store2, err := storage.NewStore(dbPath2)
	if err != nil {
		t.Fatalf("Failed to create store2: %v", err)
	}
	defer store2.Close()

	// Verify store2 is 100% empty
	initialMappings, _ := store2.GetAllActiveMappings()
	if len(initialMappings) != 0 {
		t.Fatalf("Expected store2 to be completely empty, got %d mappings", len(initialMappings))
	}

	engine2 := NewEngine(mockApple, mockGoogle, store2, "/calendars/hjemme/", "primary")

	// Plan with fresh empty SQLite
	planRecovery, err := engine2.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Recovery plan error: %v", err)
	}

	// VERIFY: 0 creates in Google, 0 creates in Apple!
	for _, a := range planRecovery.Actions {
		if a.Type == ActionCreateInGoogle {
			t.Errorf("CRITICAL: Self-healing failed: attempted to create duplicate in Google: '%s'", a.Event.Summary)
		}
		if a.Type == ActionCreateInApple {
			t.Errorf("CRITICAL: Self-healing failed: attempted to create duplicate in Apple: '%s'", a.Event.Summary)
		}
	}

	// Execute recovery plan to save baseline mappings into store2
	if err := engine2.Execute(ctx, planRecovery, false); err != nil {
		t.Fatalf("Recovery execute error: %v", err)
	}

	// VERIFY: store2 now has restored mappings!
	restoredMappings, err := store2.GetAllActiveMappings()
	if err != nil {
		t.Fatalf("Failed to fetch restored mappings: %v", err)
	}
	if len(restoredMappings) != 2 {
		t.Errorf("Expected 2 mappings re-adopted and saved to store2, got %d", len(restoredMappings))
	}

	// VERIFY: Subsequent run is 100% steady state
	planSteady, _ := engine2.Plan(ctx, start, end, loc)
	for _, a := range planSteady.Actions {
		if a.Type != ActionSkip {
			t.Errorf("Expected ActionSkip on steady state, got %v for '%s'", a.Type, a.Event.Summary)
		}
	}
}

func TestMultiSource_OptionARouting(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_multisource.db")
	store, err := storage.NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()

	familyHref := "/1047470797/calendars/hjemme/"
	privatHref := "/1047470797/calendars/privat/"

	engine := NewEngine(mockApple, mockGoogle, store, familyHref, "primary").
		WithPrivateCalendar(privatHref)

	// 1. Apple events setup:
	// Event in Privat iCloud: "PT Trening" (personal appointment, unmasked)
	ptUID := "apple-pt-123"
	mockApple.Events[ptUID] = &models.Event{
		UID:           ptUID,
		AppleHref:     privatHref + ptUID + ".ics",
		AppleETag:     "etag-pt-1",
		AppleCalendar: "private",
		Summary:       "PT Trening",
		Description:   "Møte med personlig trener",
		StartDateTime: time.Date(2026, 11, 10, 10, 0, 0, 0, loc),
		EndDateTime:   time.Date(2026, 11, 10, 11, 0, 0, 0, loc),
		Transparency:  "opaque",
	}

	// Event in Hjemme: "Foreldremøte" (family event)
	fmUID := "apple-foreldre-456"
	mockApple.Events[fmUID] = &models.Event{
		UID:           fmUID,
		AppleHref:     familyHref + fmUID + ".ics",
		AppleETag:     "etag-fm-1",
		AppleCalendar: "family",
		Summary:       "Foreldremøte",
		StartDateTime: time.Date(2026, 11, 12, 18, 0, 0, 0, loc),
		EndDateTime:   time.Date(2026, 11, 12, 19, 30, 0, 0, loc),
		Transparency:  "opaque",
	}

	// 2. Google events setup:
	// Google Event A: "X Hemmelig lunsj" (Option A prefix -> routes to Privat iCloud unmasked)
	xGID := "google-x-lunch-789"
	mockGoogle.Events[xGID] = &models.Event{
		GoogleID:      xGID,
		GoogleETag:    "etag-g-x1",
		Summary:       "X Hemmelig lunsj",
		Description:   "Lunsj på Theatercaféen",
		StartDateTime: time.Date(2026, 11, 15, 12, 0, 0, 0, loc),
		EndDateTime:   time.Date(2026, 11, 15, 13, 0, 0, 0, loc),
		Transparency:  "opaque",
	}

	// Google Event B: "Felles kino" (no prefix -> routes to Hjemme)
	fellesGID := "google-felles-kino-101"
	mockGoogle.Events[fellesGID] = &models.Event{
		GoogleID:      fellesGID,
		GoogleETag:    "etag-g-f1",
		Summary:       "Felles kino",
		StartDateTime: time.Date(2026, 11, 16, 17, 0, 0, 0, loc),
		EndDateTime:   time.Date(2026, 11, 16, 19, 0, 0, 0, loc),
		Transparency:  "opaque",
	}

	// =========================================================================
	// PHASE 1: Plan & Execute initial sync
	// =========================================================================
	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	// Verify planned actions:
	// - PT Trening -> create in Google (unmasked)
	// - Foreldremøte -> create in Google
	// - X Hemmelig lunsj -> create in Apple, CalendarURL = privatHref, Title = "Hemmelig lunsj"
	// - Felles kino -> create in Apple, CalendarURL = familyHref, Title = "Felles kino"
	var foundPT, foundFM, foundX, foundFelles bool
	for _, act := range plan1.Actions {
		switch act.Type {
		case ActionCreateInGoogle:
			if act.Event.Summary == "PT Trening" {
				foundPT = true
				if act.Reason != "Personal appointment from Privat iCloud" {
					t.Errorf("Expected reason 'Personal appointment from Privat iCloud', got '%s'", act.Reason)
				}
			}
			if act.Event.Summary == "Foreldremøte" {
				foundFM = true
			}
		case ActionCreateInApple:
			if act.Event.Summary == "Hemmelig lunsj" {
				foundX = true
				if act.CalendarURL != privatHref {
					t.Errorf("Expected X event to route to privatHref '%s', got '%s'", privatHref, act.CalendarURL)
				}
				if act.TargetCalendar != "private" {
					t.Errorf("Expected TargetCalendar 'private', got '%s'", act.TargetCalendar)
				}
			}
			if act.Event.Summary == "Felles kino" {
				foundFelles = true
				if act.CalendarURL != familyHref {
					t.Errorf("Expected non-X event to route to familyHref '%s', got '%s'", familyHref, act.CalendarURL)
				}
			}
		}
	}

	if !foundPT || !foundFM || !foundX || !foundFelles {
		t.Fatalf("Missing expected actions: PT=%v, FM=%v, X=%v, Felles=%v", foundPT, foundFM, foundX, foundFelles)
	}

	// Execute Plan 1
	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	// Verify Apple state:
	// "Hemmelig lunsj" must be in Apple under privatHref and NOT familyHref
	var appleLunch *models.Event
	for _, ev := range mockApple.Events {
		if ev.Summary == "Hemmelig lunsj" {
			appleLunch = ev
			break
		}
	}
	if appleLunch == nil {
		t.Fatalf("Expected 'Hemmelig lunsj' in Apple calendar, not found")
	}
	if !strings.HasPrefix(appleLunch.AppleHref, privatHref) {
		t.Errorf("Expected 'Hemmelig lunsj' AppleHref to start with '%s', got '%s'", privatHref, appleLunch.AppleHref)
	}

	// Verify Google state:
	// "PT Trening" must be in Google
	var googlePT *models.Event
	for _, ev := range mockGoogle.Events {
		if ev.Summary == "PT Trening" {
			googlePT = ev
			break
		}
	}
	if googlePT == nil {
		t.Fatalf("Expected 'PT Trening' in Google calendar, not found")
	}

	// =========================================================================
	// PHASE 2: Steady state check (subsequent plan should SKIP all)
	// =========================================================================
	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan2 error: %v", err)
	}
	for _, act := range plan2.Actions {
		if act.Type != ActionSkip {
			t.Errorf("Expected ActionSkip in steady state, got %s for '%s' (Reason: %s)", act.Type, act.Event.Summary, act.Reason)
		}
	}

	// =========================================================================
	// PHASE 3: Reschedule personal event in Privat iCloud -> propagates to Google
	// =========================================================================
	mockApple.Events[ptUID].StartDateTime = mockApple.Events[ptUID].StartDateTime.Add(2 * time.Hour)
	mockApple.Events[ptUID].EndDateTime = mockApple.Events[ptUID].EndDateTime.Add(2 * time.Hour)
	mockApple.Events[ptUID].AppleETag = "etag-pt-2"

	plan3, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan3 error: %v", err)
	}
	var ptUpdated bool
	for _, act := range plan3.Actions {
		if act.Type == ActionUpdateInGoogle && act.Event.Summary == "PT Trening" {
			ptUpdated = true
		}
	}
	if !ptUpdated {
		t.Errorf("Expected ActionUpdateInGoogle for 'PT Trening' after Apple reschedule")
	}
	if err := engine.Execute(ctx, plan3, false); err != nil {
		t.Fatalf("Execute3 error: %v", err)
	}

	// Verify Google has updated start time
	for _, ev := range mockGoogle.Events {
		if ev.Summary == "PT Trening" {
			if !ev.StartDateTime.Equal(mockApple.Events[ptUID].StartDateTime) {
				t.Errorf("Expected Google PT start %v, got %v", mockApple.Events[ptUID].StartDateTime, ev.StartDateTime)
			}
		}
	}

	// =========================================================================
	// PHASE 4: Edit description on Google for Option A event -> stays unmasked in Privat iCloud
	// =========================================================================
	mockGoogle.Events[xGID].Description = "Updated private lunch restaurant"
	mockGoogle.Events[xGID].GoogleETag = "etag-g-x2"

	plan4, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan4 error: %v", err)
	}
	var xUpdatedInApple bool
	for _, act := range plan4.Actions {
		if act.Type == ActionUpdateInApple && act.Event.Summary == "Hemmelig lunsj" {
			xUpdatedInApple = true
			if act.Event.Description != "Updated private lunch restaurant" {
				t.Errorf("Expected unmasked description preserved in Privat iCloud, got '%s'", act.Event.Description)
			}
		}
	}
	if !xUpdatedInApple {
		t.Errorf("Expected ActionUpdateInApple for 'Hemmelig lunsj' after Google edit")
	}
}

func TestRecurringWindowRoll_NoFalseConcurrentWrites(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.NewStore(filepath.Join(tmpDir, "test_roll.db"))
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	ctx := context.Background()
	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	// 1. Historical weekly Tuesday series ("Erik gitar"), biweekly custody ("Guttene til TK"), yearly ("Hanna bursdag")
	gitarUID := "apple-gitar-uid"
	mockApple.Events[gitarUID] = &models.Event{
		UID:           gitarUID,
		AppleHref:     "/calendars/hjemme/" + gitarUID + ".ics",
		AppleETag:     "etag-gitar-1",
		Summary:       "Erik gitar",
		StartDateTime: time.Date(2025, 9, 2, 17, 30, 0, 0, loc),
		EndDateTime:   time.Date(2025, 9, 2, 18, 0, 0, 0, loc),
		Recurrence:    []string{"FREQ=WEEKLY"},
		Transparency:  "opaque",
		Origin:        "apple",
	}

	custodyUID := "apple-tk-uid"
	mockApple.Events[custodyUID] = &models.Event{
		UID:          custodyUID,
		AppleHref:    "/calendars/hjemme/" + custodyUID + ".ics",
		AppleETag:    "etag-tk-1",
		Summary:      "Guttene til TK",
		IsAllDay:     true,
		StartDate:    "2024-10-07",
		EndDate:      "2024-10-15",
		Recurrence:   []string{"FREQ=WEEKLY;INTERVAL=2"},
		Transparency: "opaque",
		Origin:       "apple",
	}

	birthdayUID := "apple-hanna-uid"
	mockApple.Events[birthdayUID] = &models.Event{
		UID:           birthdayUID,
		AppleHref:     "/calendars/hjemme/" + birthdayUID + ".ics",
		AppleETag:     "etag-hanna-1",
		Summary:       "Hanna bursdag",
		StartDateTime: time.Date(2018, 12, 29, 9, 0, 0, 0, loc),
		EndDateTime:   time.Date(2018, 12, 29, 10, 0, 0, 0, loc),
		Recurrence:    []string{"FREQ=YEARLY"},
		Transparency:  "opaque",
		Origin:        "apple",
	}

	// Day 1: Sync on 2026-11-03
	day1 := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	plan1, err := engine.Plan(ctx, day1, day1.AddDate(0, 0, 180), loc)
	if err != nil {
		t.Fatalf("Plan1 error: %v", err)
	}
	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute1 error: %v", err)
	}

	// Verify Apple master DTSTART stayed untouched on 2025-09-02
	if mockApple.Events[gitarUID].StartDateTime.Year() != 2025 {
		t.Fatalf("Expected Apple master series year 2025, got %v", mockApple.Events[gitarUID].StartDateTime)
	}

	// Day 2: Simulate cron rolling forward to 2026-11-12 (crosses Nov 3 and Nov 10 occurrences!)
	day2 := time.Date(2026, 11, 12, 0, 0, 0, 0, loc)
	plan2, err := engine.Plan(ctx, day2, day2.AddDate(0, 0, 180), loc)
	if err != nil {
		t.Fatalf("Plan2 error: %v", err)
	}
	for _, act := range plan2.Actions {
		if act.Type != ActionSkip {
			t.Errorf("Midnight roll regression: expected ActionSkip on %s, got %s (Reason: %s)",
				act.Event.Summary, act.Type, act.Reason)
		}
	}

	// Day 3: Roll forward again to 2026-11-25, and make a genuine Apple-only edit to Erik gitar
	day3 := time.Date(2026, 11, 25, 0, 0, 0, 0, loc)
	mockApple.Events[gitarUID].Description = "Ta med noter"
	mockApple.Events[gitarUID].AppleETag = "etag-gitar-2"
	mockApple.Events[gitarUID].LastModified = day3.Add(10 * time.Hour)

	plan3, err := engine.Plan(ctx, day3, day3.AddDate(0, 0, 180), loc)
	if err != nil {
		t.Fatalf("Plan3 error: %v", err)
	}
	var gitarUpdatedGoogle bool
	for _, act := range plan3.Actions {
		if act.Event.Summary == "Erik gitar" {
			if act.Type != ActionUpdateInGoogle {
				t.Errorf("Expected ActionUpdateInGoogle for genuine Apple edit across window roll, got %s (%s)", act.Type, act.Reason)
			} else {
				gitarUpdatedGoogle = true
			}
		} else if act.Type != ActionSkip {
			t.Errorf("Expected ActionSkip for unchanged series %s across window roll, got %s", act.Event.Summary, act.Type)
		}
	}
	if !gitarUpdatedGoogle {
		t.Errorf("Expected Erik gitar update to propagate to Google")
	}
	if err := engine.Execute(ctx, plan3, false); err != nil {
		t.Fatalf("Execute3 error: %v", err)
	}

	// Day 4: Roll past Hanna bursdag (2027-01-15) -> must remain 100% ActionSkip
	day4 := time.Date(2027, 1, 15, 0, 0, 0, 0, loc)
	plan4, err := engine.Plan(ctx, day4, day4.AddDate(0, 0, 180), loc)
	if err != nil {
		t.Fatalf("Plan4 error: %v", err)
	}
	for _, act := range plan4.Actions {
		if act.Type != ActionSkip {
			t.Errorf("Expected ActionSkip on Day 4 for %s, got %s (%s)", act.Event.Summary, act.Type, act.Reason)
		}
	}
}

func TestPTMasking_CreateBackfillAndProtectGoogle(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.NewStore(filepath.Join(tmpDir, "test_pt_mask.db"))
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary").
		WithPrivateCalendar("/calendars/private/")

	// 1. Brand new Google PT event -> created in Apple Hjemme as "Crossfit" with cleared details
	ptNewStart := time.Date(2026, 12, 10, 12, 0, 0, 0, loc)
	mockGoogle.Events["gid-pt-new"] = &models.Event{
		GoogleID:      "gid-pt-new",
		GoogleETag:    "gtag-new",
		Summary:       "Thor Ingham, PT-timen er i boks!",
		Description:   "Trainer: Aina Wie Haveland",
		Location:      "Crossfit Bryggen",
		StartDateTime: ptNewStart,
		EndDateTime:   ptNewStart.Add(55 * time.Minute),
		TimeZone:      "Europe/Oslo",
		Origin:        "google",
	}

	// 2. Existing unmasked PT event in Apple Hjemme + Google (IsPrivateMasked=false)
	ptOldStart := time.Date(2026, 12, 12, 10, 0, 0, 0, loc)
	oldUID := "calsync-gid-pt-old"
	oldGID := "gid-pt-old"
	oldApple := &models.Event{
		UID:           oldUID,
		AppleHref:     "/calendars/hjemme/" + oldUID + ".ics",
		AppleETag:     "atag-old",
		Summary:       "PT 55 - Thor Ingham and Aina Wie Haveland",
		Description:   "Booked PT session",
		Location:      "Crossfit Bryggen",
		StartDateTime: ptOldStart,
		EndDateTime:   ptOldStart.Add(55 * time.Minute),
		TimeZone:      "Europe/Oslo",
		Origin:        "google",
		GoogleID:      oldGID,
		AppleCalendar: "family",
	}
	oldGoogle := &models.Event{
		GoogleID:      oldGID,
		GoogleETag:    "gtag-old",
		Summary:       "PT 55 - Thor Ingham and Aina Wie Haveland",
		Description:   "Booked PT session",
		Location:      "Crossfit Bryggen",
		StartDateTime: ptOldStart,
		EndDateTime:   ptOldStart.Add(55 * time.Minute),
		TimeZone:      "Europe/Oslo",
		Origin:        "google",
	}
	mockApple.Events[oldUID] = oldApple
	mockGoogle.Events[oldGID] = oldGoogle
	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:        oldUID,
		AppleHref:       oldApple.AppleHref,
		AppleETag:       oldApple.AppleETag,
		GoogleID:        oldGID,
		GoogleETag:      oldGoogle.GoogleETag,
		Summary:         oldApple.Summary,
		BaseAppleHash:   oldApple.ComputeHash(),
		BaseGoogleHash:  oldGoogle.ComputeHash(),
		BaseTimeHash:    oldGoogle.TimeHash(),
		IsPrivateMasked: false,
		Status:          "active",
	})

	// 4. Existing PT event in Privat iCloud -> must stay unmasked
	privStart := time.Date(2026, 12, 14, 10, 0, 0, 0, loc)
	privUID := "priv-pt-uid"
	privGID := "gid-pt-priv"
	privApple := &models.Event{
		UID:           privUID,
		AppleHref:     "/calendars/private/" + privUID + ".ics",
		AppleETag:     "atag-priv",
		Summary:       "PT 55 - Thor Ingham and Aina Wie Haveland",
		Description:   "Private notes",
		Location:      "Crossfit Bryggen",
		StartDateTime: privStart,
		EndDateTime:   privStart.Add(55 * time.Minute),
		TimeZone:      "Europe/Oslo",
		Origin:        "apple",
		AppleCalendar: "private",
	}
	privGoogle := &models.Event{
		GoogleID:      privGID,
		GoogleETag:    "gtag-priv",
		UID:           privUID,
		Summary:       "PT 55 - Thor Ingham and Aina Wie Haveland",
		Description:   "Private notes",
		Location:      "Crossfit Bryggen",
		StartDateTime: privStart,
		EndDateTime:   privStart.Add(55 * time.Minute),
		TimeZone:      "Europe/Oslo",
		Origin:        "apple",
	}
	mockApple.Events[privUID] = privApple
	mockGoogle.Events[privGID] = privGoogle
	_ = store.SaveMapping(&storage.EventMapping{
		AppleUID:        privUID,
		AppleHref:       privApple.AppleHref,
		AppleETag:       privApple.AppleETag,
		GoogleID:        privGID,
		GoogleETag:      privGoogle.GoogleETag,
		Summary:         privApple.Summary,
		BaseAppleHash:   privApple.ComputeHash(),
		BaseGoogleHash:  privGoogle.ComputeHash(),
		BaseTimeHash:    privGoogle.TimeHash(),
		IsPrivateMasked: false,
		Status:          "active",
	})

	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan1 error: %v", err)
	}

	var gotCreateNew, gotUpdateOld bool
	for _, a := range plan1.Actions {
		switch {
		case a.Type == ActionCreateInApple && a.Event.GoogleID == "gid-pt-new":
			gotCreateNew = true
			if a.Event.Summary != "Crossfit" || a.Event.Description != "" || a.Event.Location != "" || !a.IsPrivate {
				t.Errorf("Expected new PT create masked to Crossfit with cleared details, got %+v (isPrivate=%v)", a.Event, a.IsPrivate)
			}
		case a.Type == ActionUpdateInApple && a.TargetID == oldUID:
			gotUpdateOld = true
			if a.Event.Summary != "Crossfit" || a.Event.Description != "" || a.Event.Location != "" || !a.IsPrivate {
				t.Errorf("Expected old PT backfill masked to Crossfit with cleared details, got %+v (isPrivate=%v)", a.Event, a.IsPrivate)
			}
		case a.TargetID == privGID && a.Type != ActionSkip:
			t.Errorf("Expected Privat iCloud PT event to stay ActionSkip/unmasked, got %s (%s)", a.Type, a.Reason)
		}
	}
	if !gotCreateNew || !gotUpdateOld {
		t.Fatalf("Missing expected actions: gotCreateNew=%v, gotUpdateOld=%v", gotCreateNew, gotUpdateOld)
	}

	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute1 error: %v", err)
	}

	// Verify Apple Hjemme events are masked, Google & Privat iCloud remain untouched
	newApple := mockApple.Events["calsync-gid-pt-new"]
	if newApple == nil || newApple.Summary != "Crossfit" || newApple.Description != "" || newApple.Location != "" {
		t.Fatalf("New Apple PT event not masked as expected: %+v", newApple)
	}
	if mockGoogle.Events["gid-pt-new"].Summary != "Thor Ingham, PT-timen er i boks!" {
		t.Errorf("Google new PT summary altered: %s", mockGoogle.Events["gid-pt-new"].Summary)
	}
	if mockApple.Events[oldUID].Summary != "Crossfit" || mockApple.Events[oldUID].Description != "" || mockApple.Events[oldUID].Location != "" {
		t.Errorf("Backfilled Apple PT event not masked as expected: %+v", mockApple.Events[oldUID])
	}
	if mockGoogle.Events[oldGID].Summary != "PT 55 - Thor Ingham and Aina Wie Haveland" {
		t.Errorf("Google old PT summary altered: %s", mockGoogle.Events[oldGID].Summary)
	}
	if mockApple.Events[privUID].Summary != "PT 55 - Thor Ingham and Aina Wie Haveland" {
		t.Errorf("Privat iCloud PT summary should remain unmasked, got %s", mockApple.Events[privUID].Summary)
	}

	mOld, _ := store.GetActiveByGoogleID(oldGID)
	if mOld == nil || !mOld.IsPrivateMasked {
		t.Errorf("Expected old PT mapping to have IsPrivateMasked=true, got %+v", mOld)
	}
	mNew, _ := store.GetActiveByGoogleID("gid-pt-new")
	if mNew == nil || !mNew.IsPrivateMasked {
		t.Errorf("Expected new PT mapping to have IsPrivateMasked=true, got %+v", mNew)
	}

	// Steady state: Plan 2 must be 100% ActionSkip
	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan2 error: %v", err)
	}
	for _, a := range plan2.Actions {
		if a.Type != ActionSkip {
			t.Errorf("Steady-state Plan2 expected ActionSkip, got %s on %s (%s)", a.Type, a.Event.Summary, a.Reason)
		}
	}

	// 3. Move the masked Apple Hjemme event in time -> Google updates time only, keeps PT title/desc/loc
	movedStart := ptOldStart.Add(2 * time.Hour)
	mockApple.Events[oldUID].StartDateTime = movedStart
	mockApple.Events[oldUID].EndDateTime = movedStart.Add(55 * time.Minute)
	mockApple.Events[oldUID].LastModified = ptOldStart.Add(3 * time.Hour)

	plan3, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan3 error: %v", err)
	}
	var gotMoveGoogle bool
	for _, a := range plan3.Actions {
		if a.Type == ActionUpdateInGoogle && a.TargetID == oldGID {
			gotMoveGoogle = true
		}
	}
	if !gotMoveGoogle {
		t.Fatalf("Expected ActionUpdateInGoogle when masked Apple PT event moved")
	}
	if err := engine.Execute(ctx, plan3, false); err != nil {
		t.Fatalf("Execute3 error: %v", err)
	}
	gMoved := mockGoogle.Events[oldGID]
	if !gMoved.StartDateTime.Equal(movedStart) {
		t.Errorf("Expected Google start time updated to %v, got %v", movedStart, gMoved.StartDateTime)
	}
	if gMoved.Summary != "PT 55 - Thor Ingham and Aina Wie Haveland" || gMoved.Description != "Booked PT session" || gMoved.Location != "Crossfit Bryggen" {
		t.Errorf("Google PT details were overwritten: %+v", gMoved)
	}
}

func TestPTMasking_AppleOriginNeverMasked(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.NewStore(filepath.Join(tmpDir, "test_pt_apple_origin.db"))
	if err != nil {
		t.Fatalf("Failed to open test store: %v", err)
	}
	defer store.Close()

	loc, _ := time.LoadLocation("Europe/Oslo")
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 180)
	ctx := context.Background()

	mockApple := NewMockApple()
	mockGoogle := NewMockGoogle()
	engine := NewEngine(mockApple, mockGoogle, store, "/calendars/hjemme/", "primary")

	st := time.Date(2026, 12, 15, 17, 0, 0, 0, loc)
	appleUID := "apple-pt-uid"
	mockApple.Events[appleUID] = &models.Event{
		UID:           appleUID,
		AppleHref:     "/calendars/hjemme/" + appleUID + ".ics",
		AppleETag:     "atag-1",
		Summary:       "PT med venninne",
		Description:   "SATS session",
		Location:      "SATS",
		StartDateTime: st,
		EndDateTime:   st.Add(1 * time.Hour),
		TimeZone:      "Europe/Oslo",
		Origin:        "apple",
		AppleCalendar: "family",
	}

	// Plan 1 + Execute 1: syncs Apple -> Google unmasked
	plan1, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan1 error: %v", err)
	}
	if len(plan1.Actions) != 1 || plan1.Actions[0].Type != ActionCreateInGoogle {
		t.Fatalf("Expected 1 ActionCreateInGoogle, got %+v", plan1.Actions)
	}
	if err := engine.Execute(ctx, plan1, false); err != nil {
		t.Fatalf("Execute1 error: %v", err)
	}

	m, err := store.GetActiveByAppleUID(appleUID)
	if err != nil || m == nil {
		t.Fatalf("Expected active mapping for %s", appleUID)
	}
	if m.IsPrivateMasked {
		t.Errorf("Expected IsPrivateMasked=false for Apple-origin PT event")
	}
	gEv := mockGoogle.Events[m.GoogleID]
	if gEv == nil || gEv.Summary != "PT med venninne" || gEv.Origin != "apple" {
		t.Fatalf("Expected Google event unmasked with origin=apple, got %+v", gEv)
	}

	// Plan 2: steady state -> must be ActionSkip (NOT ActionUpdateInApple!)
	plan2, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan2 error: %v", err)
	}
	if len(plan2.Actions) != 1 || plan2.Actions[0].Type != ActionSkip {
		t.Fatalf("Expected ActionSkip for Apple-origin PT event on Plan2, got %+v", plan2.Actions)
	}
	if mockApple.Events[appleUID].Summary != "PT med venninne" ||
		mockApple.Events[appleUID].Description != "SATS session" ||
		mockApple.Events[appleUID].Location != "SATS" {
		t.Errorf("Apple-origin PT event should remain untouched, got %+v", mockApple.Events[appleUID])
	}

	// Plan 3: simulate Google-side time edit on that Apple-origin event -> Apple updates time, stays unmasked
	newStart := st.Add(1 * time.Hour)
	mockGoogle.Events[m.GoogleID].StartDateTime = newStart
	mockGoogle.Events[m.GoogleID].EndDateTime = newStart.Add(1 * time.Hour)
	mockGoogle.Events[m.GoogleID].LastModified = st.Add(2 * time.Hour)

	plan3, err := engine.Plan(ctx, start, end, loc)
	if err != nil {
		t.Fatalf("Plan3 error: %v", err)
	}
	if len(plan3.Actions) != 1 || plan3.Actions[0].Type != ActionUpdateInApple {
		t.Fatalf("Expected ActionUpdateInApple, got %+v", plan3.Actions)
	}
	if err := engine.Execute(ctx, plan3, false); err != nil {
		t.Fatalf("Execute3 error: %v", err)
	}
	updatedApple := mockApple.Events[appleUID]
	if updatedApple.Summary != "PT med venninne" || updatedApple.Description != "SATS session" || updatedApple.Location != "SATS" {
		t.Errorf("Expected Apple-origin PT event to stay unmasked after Google time edit, got %+v", updatedApple)
	}
	m2, _ := store.GetActiveByAppleUID(appleUID)
	if m2 == nil || m2.IsPrivateMasked {
		t.Errorf("Expected IsPrivateMasked to remain false, got %+v", m2)
	}
}
