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

	// 1. Insert mapping
	m := &EventMapping{
		Direction:   "apple_to_google",
		AppleUID:    "TEST-UID-123",
		AppleHref:   "/calendars/hjemme/TEST-UID-123.ics",
		AppleETag:   "etag-1",
		GoogleID:    "gid-456",
		Summary:     "Guttene til TK",
		ContentHash: "hash-abc-123",
		IsImmutable: true,
	}

	if err := store.SaveMapping(m); err != nil {
		t.Fatalf("Failed to save mapping: %v", err)
	}

	// 2. Query by Apple UID
	gotApple, err := store.GetByAppleUID("TEST-UID-123")
	if err != nil {
		t.Fatalf("Failed to get by Apple UID: %v", err)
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

	// 3. Query by Google ID
	gotGoogle, err := store.GetByGoogleID("gid-456")
	if err != nil {
		t.Fatalf("Failed to get by Google ID: %v", err)
	}
	if gotGoogle == nil || gotGoogle.AppleUID != "TEST-UID-123" {
		t.Fatalf("Expected mapping by Google ID mismatch: %v", gotGoogle)
	}

	// 4. Update mapping
	gotApple.ContentHash = "new-hash-789"
	if err := store.SaveMapping(gotApple); err != nil {
		t.Fatalf("Failed to update mapping: %v", err)
	}

	updated, _ := store.GetByAppleUID("TEST-UID-123")
	if updated.ContentHash != "new-hash-789" {
		t.Errorf("Expected updated hash new-hash-789, got %s", updated.ContentHash)
	}

	// 5. Test log record
	if err := store.RecordLog("apple_to_google", "create", "TEST-UID-123", "gid-456", "Guttene til TK", "Test log"); err != nil {
		t.Errorf("Failed to record log: %v", err)
	}

	_ = os.Remove(dbPath)
}
