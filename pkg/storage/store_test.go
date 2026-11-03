package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreOperations(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_calsync.db")

	store, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("Failed to create store: %v", err)
	}
	defer store.Close()

	// 1. Insert mapping with 3-way hashes
	m := &EventMapping{
		AppleUID:        "TEST-UID-123",
		AppleHref:       "/calendars/hjemme/TEST-UID-123.ics",
		AppleETag:       "apple-etag-1",
		GoogleID:        "gid-456",
		GoogleETag:      "google-etag-1",
		Summary:         "Guttene til TK",
		BaseAppleHash:   "hash-apple-1",
		BaseGoogleHash:  "hash-google-1",
		BaseTimeHash:    "time-hash-1",
		IsPrivateMasked: false,
		IsImmutable:     true,
		Status:          "active",
	}

	if err := store.SaveMapping(m); err != nil {
		t.Fatalf("Failed to save mapping: %v", err)
	}

	// 2. Query active by Apple UID
	gotApple, err := store.GetActiveByAppleUID("TEST-UID-123")
	if err != nil {
		t.Fatalf("Failed to get active by Apple UID: %v", err)
	}
	if gotApple == nil {
		t.Fatalf("Expected mapping not found")
	}
	if gotApple.GoogleID != "gid-456" {
		t.Errorf("Expected GoogleID gid-456, got %s", gotApple.GoogleID)
	}
	if !gotApple.IsImmutable {
		t.Errorf("Expected IsImmutable to be true")
	}

	// 3. Query active by Google ID
	gotGoogle, err := store.GetActiveByGoogleID("gid-456")
	if err != nil {
		t.Fatalf("Failed to get active by Google ID: %v", err)
	}
	if gotGoogle == nil || gotGoogle.AppleUID != "TEST-UID-123" {
		t.Fatalf("Expected mapping by Google ID mismatch: %v", gotGoogle)
	}

	// 4. Update snapshot hashes
	gotApple.BaseAppleHash = "hash-apple-2"
	if err := store.SaveMapping(gotApple); err != nil {
		t.Fatalf("Failed to update mapping: %v", err)
	}

	updated, _ := store.GetActiveByAppleUID("TEST-UID-123")
	if updated.BaseAppleHash != "hash-apple-2" {
		t.Errorf("Expected updated hash hash-apple-2, got %s", updated.BaseAppleHash)
	}

	// 5. Test tombstoning
	if err := store.MarkTombstone(updated.ID); err != nil {
		t.Fatalf("Failed to mark tombstone: %v", err)
	}

	activeAfter, _ := store.GetActiveByAppleUID("TEST-UID-123")
	if activeAfter != nil {
		t.Errorf("Expected active mapping to be nil after tombstone")
	}

	tomb, err := store.GetTombstoneByAppleUID("TEST-UID-123")
	if err != nil || tomb == nil {
		t.Errorf("Expected tombstone to be retrievable, got %v", tomb)
	}

	// 6. Test log record
	if err := store.RecordLog("two_way", "update", "TEST-UID-123", "gid-456", "Guttene til TK", "Test log"); err != nil {
		t.Errorf("Failed to record log: %v", err)
	}

	_ = os.Remove(dbPath)
}
