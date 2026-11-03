package storage

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type EventMapping struct {
	ID          int64
	Direction   string // "apple_to_google" or "google_to_apple"
	AppleUID    string
	AppleHref   string
	AppleETag   string
	GoogleID    string
	Summary     string
	ContentHash string
	IsImmutable bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type SyncLog struct {
	ID        int64
	Direction string
	Action    string // "create", "update", "delete", "skip"
	AppleUID  string
	GoogleID  string
	Summary   string
	Details   string
	Timestamp time.Time
}

type Store struct {
	db *sql.DB
}

// NewStore initializes the SQLite database and ensures the schema exists
func NewStore(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database %s: %w", dbPath, err)
	}

	// Enable WAL mode for better concurrency and performance
	if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to set WAL mode: %w", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS event_mappings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		direction TEXT NOT NULL,
		apple_uid TEXT,
		apple_href TEXT,
		apple_etag TEXT,
		google_id TEXT,
		summary TEXT,
		content_hash TEXT NOT NULL,
		is_immutable INTEGER DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE UNIQUE INDEX IF NOT EXISTS idx_mappings_apple_uid ON event_mappings(apple_uid) WHERE apple_uid IS NOT NULL AND apple_uid != '';
	CREATE UNIQUE INDEX IF NOT EXISTS idx_mappings_google_id ON event_mappings(google_id) WHERE google_id IS NOT NULL AND google_id != '';

	CREATE TABLE IF NOT EXISTS sync_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		direction TEXT NOT NULL,
		action TEXT NOT NULL,
		apple_uid TEXT,
		google_id TEXT,
		summary TEXT,
		details TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	`

	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// GetByAppleUID returns the mapping for a given Apple UID
func (s *Store) GetByAppleUID(appleUID string) (*EventMapping, error) {
	query := `SELECT id, direction, apple_uid, apple_href, apple_etag, google_id, summary, content_hash, is_immutable, created_at, updated_at
	          FROM event_mappings WHERE apple_uid = ? LIMIT 1`
	row := s.db.QueryRow(query, appleUID)

	var m EventMapping
	var isImm int
	var appleHref, appleETag, googleID, summary sql.NullString

	err := row.Scan(&m.ID, &m.Direction, &m.AppleUID, &appleHref, &appleETag, &googleID, &summary, &m.ContentHash, &isImm, &m.CreatedAt, &m.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	m.AppleHref = appleHref.String
	m.AppleETag = appleETag.String
	m.GoogleID = googleID.String
	m.Summary = summary.String
	m.IsImmutable = (isImm == 1)
	return &m, nil
}

// GetByGoogleID returns the mapping for a given Google Event ID
func (s *Store) GetByGoogleID(googleID string) (*EventMapping, error) {
	query := `SELECT id, direction, apple_uid, apple_href, apple_etag, google_id, summary, content_hash, is_immutable, created_at, updated_at
	          FROM event_mappings WHERE google_id = ? LIMIT 1`
	row := s.db.QueryRow(query, googleID)

	var m EventMapping
	var isImm int
	var appleHref, appleETag, appleUID, summary sql.NullString

	err := row.Scan(&m.ID, &m.Direction, &appleUID, &appleHref, &appleETag, &m.GoogleID, &summary, &m.ContentHash, &isImm, &m.CreatedAt, &m.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	m.AppleUID = appleUID.String
	m.AppleHref = appleHref.String
	m.AppleETag = appleETag.String
	m.Summary = summary.String
	m.IsImmutable = (isImm == 1)
	return &m, nil
}

// SaveMapping inserts or updates an event mapping
func (s *Store) SaveMapping(m *EventMapping) error {
	now := time.Now().UTC()
	isImm := 0
	if m.IsImmutable {
		isImm = 1
	}

	if m.ID == 0 {
		query := `INSERT INTO event_mappings (direction, apple_uid, apple_href, apple_etag, google_id, summary, content_hash, is_immutable, created_at, updated_at)
		          VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		res, err := s.db.Exec(query, m.Direction, m.AppleUID, m.AppleHref, m.AppleETag, m.GoogleID, m.Summary, m.ContentHash, isImm, now, now)
		if err != nil {
			return fmt.Errorf("failed to insert mapping: %w", err)
		}
		id, err := res.LastInsertId()
		if err == nil {
			m.ID = id
		}
	} else {
		query := `UPDATE event_mappings
		          SET direction = ?, apple_uid = ?, apple_href = ?, apple_etag = ?, google_id = ?, summary = ?, content_hash = ?, is_immutable = ?, updated_at = ?
		          WHERE id = ?`
		_, err := s.db.Exec(query, m.Direction, m.AppleUID, m.AppleHref, m.AppleETag, m.GoogleID, m.Summary, m.ContentHash, isImm, now, m.ID)
		if err != nil {
			return fmt.Errorf("failed to update mapping %d: %w", m.ID, err)
		}
	}
	return nil
}

// DeleteMapping removes a mapping by ID
func (s *Store) DeleteMapping(id int64) error {
	_, err := s.db.Exec("DELETE FROM event_mappings WHERE id = ?", id)
	return err
}

// GetAllMappings returns all active event mappings
func (s *Store) GetAllMappings() ([]*EventMapping, error) {
	rows, err := s.db.Query(`SELECT id, direction, apple_uid, apple_href, apple_etag, google_id, summary, content_hash, is_immutable, created_at, updated_at FROM event_mappings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*EventMapping
	for rows.Next() {
		var m EventMapping
		var isImm int
		var appleUID, appleHref, appleETag, googleID, summary sql.NullString
		if err := rows.Scan(&m.ID, &m.Direction, &appleUID, &appleHref, &appleETag, &googleID, &summary, &m.ContentHash, &isImm, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.AppleUID = appleUID.String
		m.AppleHref = appleHref.String
		m.AppleETag = appleETag.String
		m.GoogleID = googleID.String
		m.Summary = summary.String
		m.IsImmutable = (isImm == 1)
		list = append(list, &m)
	}
	return list, nil
}

// RecordLog writes a sync history entry
func (s *Store) RecordLog(direction, action, appleUID, googleID, summary, details string) error {
	query := `INSERT INTO sync_logs (direction, action, apple_uid, google_id, summary, details, timestamp)
	          VALUES (?, ?, ?, ?, ?, ?, ?)`
	_, err := s.db.Exec(query, direction, action, appleUID, googleID, summary, details, time.Now().UTC())
	return err
}
