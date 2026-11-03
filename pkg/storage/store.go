package storage

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type EventMapping struct {
	ID              int64
	AppleUID        string
	AppleHref       string
	AppleETag       string
	GoogleID        string
	GoogleETag      string
	Summary         string
	BaseAppleHash   string
	BaseGoogleHash  string
	BaseTimeHash    string
	IsPrivateMasked bool
	IsImmutable     bool
	Status          string // "active" or "tombstone"
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type SyncLog struct {
	ID        int64
	Direction string
	Action    string // "create", "update", "delete", "skip", "conflict"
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

	// Enable WAL mode for high performance and concurrency
	if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to set WAL mode: %w", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS event_mappings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		apple_uid TEXT,
		apple_href TEXT,
		apple_etag TEXT,
		google_id TEXT,
		google_etag TEXT,
		summary TEXT,
		base_apple_hash TEXT NOT NULL DEFAULT '',
		base_google_hash TEXT NOT NULL DEFAULT '',
		base_time_hash TEXT NOT NULL DEFAULT '',
		is_private_masked INTEGER DEFAULT 0,
		is_immutable INTEGER DEFAULT 0,
		status TEXT DEFAULT 'active',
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

	// Dynamic migration helpers for backwards compatibility
	migrations := []string{
		"ALTER TABLE event_mappings ADD COLUMN google_etag TEXT;",
		"ALTER TABLE event_mappings ADD COLUMN base_apple_hash TEXT DEFAULT '';",
		"ALTER TABLE event_mappings ADD COLUMN base_google_hash TEXT DEFAULT '';",
		"ALTER TABLE event_mappings ADD COLUMN base_time_hash TEXT DEFAULT '';",
		"ALTER TABLE event_mappings ADD COLUMN is_private_masked INTEGER DEFAULT 0;",
		"ALTER TABLE event_mappings ADD COLUMN status TEXT DEFAULT 'active';",
	}
	for _, m := range migrations {
		_, _ = db.Exec(m)
	}

	if err := migrateLegacySchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate legacy schema: %w", err)
	}

	return &Store{db: db}, nil
}

func migrateLegacySchema(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(event_mappings);")
	if err != nil {
		return nil
	}
	defer rows.Close()

	hasLegacyConstraints := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dfltValue sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err == nil {
			if (name == "direction" || name == "content_hash") && notnull == 1 {
				hasLegacyConstraints = true
			}
		}
	}

	if hasLegacyConstraints {
		migration := `
		CREATE TABLE event_mappings_v2 (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			apple_uid TEXT,
			apple_href TEXT,
			apple_etag TEXT,
			google_id TEXT,
			google_etag TEXT,
			summary TEXT,
			base_apple_hash TEXT NOT NULL DEFAULT '',
			base_google_hash TEXT NOT NULL DEFAULT '',
			base_time_hash TEXT NOT NULL DEFAULT '',
			is_private_masked INTEGER DEFAULT 0,
			is_immutable INTEGER DEFAULT 0,
			status TEXT DEFAULT 'active',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO event_mappings_v2 (id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary, base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at)
		SELECT id, apple_uid, apple_href, apple_etag, google_id, 
		       COALESCE(google_etag, ''), 
		       summary, 
		       COALESCE(base_apple_hash, ''), 
		       COALESCE(base_google_hash, ''), 
		       COALESCE(base_time_hash, ''), 
		       COALESCE(is_private_masked, 0), 
		       COALESCE(is_immutable, 0), 
		       COALESCE(status, 'active'), 
		       created_at, updated_at 
		FROM event_mappings;
		DROP TABLE event_mappings;
		ALTER TABLE event_mappings_v2 RENAME TO event_mappings;
		CREATE UNIQUE INDEX IF NOT EXISTS idx_mappings_apple_uid ON event_mappings(apple_uid) WHERE apple_uid IS NOT NULL AND apple_uid != '';
		CREATE UNIQUE INDEX IF NOT EXISTS idx_mappings_google_id ON event_mappings(google_id) WHERE google_id IS NOT NULL AND google_id != '';
		`
		_, err = db.Exec(migration)
		return err
	}
	return nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func scanMapping(row interface{ Scan(dest ...any) error }) (*EventMapping, error) {
	var m EventMapping
	var isPriv, isImm int
	var appleUID, appleHref, appleETag, googleID, googleETag, summary, baseApple, baseGoogle, baseTime, status sql.NullString

	err := row.Scan(
		&m.ID, &appleUID, &appleHref, &appleETag,
		&googleID, &googleETag, &summary,
		&baseApple, &baseGoogle, &baseTime,
		&isPriv, &isImm, &status,
		&m.CreatedAt, &m.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	m.AppleUID = appleUID.String
	m.AppleHref = appleHref.String
	m.AppleETag = appleETag.String
	m.GoogleID = googleID.String
	m.GoogleETag = googleETag.String
	m.Summary = summary.String
	m.BaseAppleHash = baseApple.String
	m.BaseGoogleHash = baseGoogle.String
	m.BaseTimeHash = baseTime.String
	m.IsPrivateMasked = (isPriv == 1)
	m.IsImmutable = (isImm == 1)
	m.Status = status.String
	if m.Status == "" {
		m.Status = "active"
	}
	return &m, nil
}

// GetActiveByAppleUID finds an active mapping by Apple UID
func (s *Store) GetActiveByAppleUID(appleUID string) (*EventMapping, error) {
	query := `SELECT id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
	                 base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
	          FROM event_mappings WHERE apple_uid = ? AND status = 'active' LIMIT 1`
	row := s.db.QueryRow(query, appleUID)
	return scanMapping(row)
}

// GetActiveByGoogleID finds an active mapping by Google Event ID
func (s *Store) GetActiveByGoogleID(googleID string) (*EventMapping, error) {
	query := `SELECT id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
	                 base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
	          FROM event_mappings WHERE google_id = ? AND status = 'active' LIMIT 1`
	row := s.db.QueryRow(query, googleID)
	return scanMapping(row)
}

// GetTombstoneByAppleUID checks if an event was previously deleted
func (s *Store) GetTombstoneByAppleUID(appleUID string) (*EventMapping, error) {
	query := `SELECT id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
	                 base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
	          FROM event_mappings WHERE apple_uid = ? AND status = 'tombstone' LIMIT 1`
	row := s.db.QueryRow(query, appleUID)
	return scanMapping(row)
}

// GetTombstoneByGoogleID checks if an event was previously deleted
func (s *Store) GetTombstoneByGoogleID(googleID string) (*EventMapping, error) {
	query := `SELECT id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
	                 base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
	          FROM event_mappings WHERE google_id = ? AND status = 'tombstone' LIMIT 1`
	row := s.db.QueryRow(query, googleID)
	return scanMapping(row)
}

// SaveMapping creates or updates a mapping with snapshot baseline hashes
func (s *Store) SaveMapping(m *EventMapping) error {
	now := time.Now().UTC()
	isPriv := 0
	if m.IsPrivateMasked {
		isPriv = 1
	}
	isImm := 0
	if m.IsImmutable {
		isImm = 1
	}
	if m.Status == "" {
		m.Status = "active"
	}

	if m.ID == 0 {
		query := `INSERT INTO event_mappings (
			apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
			base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		res, err := s.db.Exec(query,
			m.AppleUID, m.AppleHref, m.AppleETag, m.GoogleID, m.GoogleETag, m.Summary,
			m.BaseAppleHash, m.BaseGoogleHash, m.BaseTimeHash, isPriv, isImm, m.Status, now, now,
		)
		if err != nil {
			return fmt.Errorf("failed to insert mapping: %w", err)
		}
		id, err := res.LastInsertId()
		if err == nil {
			m.ID = id
		}
	} else {
		query := `UPDATE event_mappings SET
			apple_uid = ?, apple_href = ?, apple_etag = ?, google_id = ?, google_etag = ?, summary = ?,
			base_apple_hash = ?, base_google_hash = ?, base_time_hash = ?, is_private_masked = ?, is_immutable = ?, status = ?, updated_at = ?
		WHERE id = ?`
		_, err := s.db.Exec(query,
			m.AppleUID, m.AppleHref, m.AppleETag, m.GoogleID, m.GoogleETag, m.Summary,
			m.BaseAppleHash, m.BaseGoogleHash, m.BaseTimeHash, isPriv, isImm, m.Status, now, m.ID,
		)
		if err != nil {
			return fmt.Errorf("failed to update mapping %d: %w", m.ID, err)
		}
	}
	return nil
}

// MarkTombstone transitions an active mapping into a tombstone
func (s *Store) MarkTombstone(id int64) error {
	now := time.Now().UTC()
	_, err := s.db.Exec("UPDATE event_mappings SET status = 'tombstone', updated_at = ? WHERE id = ?", now, id)
	return err
}

// GetAllActiveMappings returns all active event mappings
func (s *Store) GetAllActiveMappings() ([]*EventMapping, error) {
	rows, err := s.db.Query(`SELECT id, apple_uid, apple_href, apple_etag, google_id, google_etag, summary,
	                                base_apple_hash, base_google_hash, base_time_hash, is_private_masked, is_immutable, status, created_at, updated_at
	                         FROM event_mappings WHERE status = 'active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*EventMapping
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, m)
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
