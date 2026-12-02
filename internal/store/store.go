// Package store wraps the SQLite database used as the shared queue
// and catalog cache between the TUI and worker.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the SQLite database at path,
// applies the schema and migrations, and sets the required PRAGMAs.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir for db: %w", err)
	}

	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if err := applySchemaAndMigrations(db); err != nil {
		db.Close()
		return nil, err
	}

	return &Store{db: db}, nil
}

func applySchemaAndMigrations(db *sql.DB) (err error) {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return fmt.Errorf("get migration connection: %w", err)
	}
	defer conn.Close()

	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if _, rollbackErr := conn.ExecContext(ctx, `ROLLBACK`); rollbackErr != nil && err == nil {
			err = fmt.Errorf("rollback schema migration: %w", rollbackErr)
		}
	}()

	if _, err := conn.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	if err := migrateSeriesDetails(conn); err != nil {
		return fmt.Errorf("migrate series details: %w", err)
	}
	if err := migrateJobEpisodeMetadata(conn); err != nil {
		return fmt.Errorf("migrate job episode metadata: %w", err)
	}
	if err := migrateJobQueueMetadata(conn); err != nil {
		return fmt.Errorf("migrate job queue metadata: %w", err)
	}
	if err := migrateJobSourceMetadata(conn); err != nil {
		return fmt.Errorf("migrate job source metadata: %w", err)
	}
	if err := migrateMediathekItemMapping(conn); err != nil {
		return fmt.Errorf("migrate Mediathek item mapping: %w", err)
	}
	if err := migrateDiscMappingMetadata(conn); err != nil {
		return fmt.Errorf("migrate disc mapping metadata: %w", err)
	}
	if err := migrateDiscExcluded(conn); err != nil {
		return fmt.Errorf("migrate disc exclusion metadata: %w", err)
	}
	if err := migrateDiscManifestPath(conn); err != nil {
		return fmt.Errorf("migrate disc manifest path: %w", err)
	}
	if err := migrateDiscMetadataPreview(conn); err != nil {
		return fmt.Errorf("migrate disc metadata preview: %w", err)
	}
	if err := migrateDiscRereadRequestType(conn); err != nil {
		return fmt.Errorf("migrate disc reread request type: %w", err)
	}
	if err := migrateDiscPreferenceModes(conn); err != nil {
		return fmt.Errorf("migrate disc preference modes: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit schema migration: %w", err)
	}

	committed = true
	return nil
}

func migrateDiscMetadataPreview(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "disc_title_previews")
	if err != nil {
		return err
	}
	ctx := context.Background()
	if !columns["recognition_json"] {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE disc_title_previews ADD COLUMN recognition_json TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !columns["metadata_only"] {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE disc_title_previews ADD COLUMN metadata_only INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func migrateDiscRereadRequestType(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "disc_reread_requests")
	if err != nil {
		return err
	}
	if columns["request_type"] {
		return nil
	}
	_, err = conn.ExecContext(context.Background(),
		`ALTER TABLE disc_reread_requests ADD COLUMN request_type TEXT NOT NULL DEFAULT 'read'`)
	return err
}

func migrateDiscPreferenceModes(conn *sql.Conn) error {
	var definition string
	if err := conn.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='disc_preferences'`).Scan(&definition); err != nil {
		return err
	}
	if strings.Contains(definition, "'selective'") {
		return nil
	}
	ctx := context.Background()
	statements := []string{
		`ALTER TABLE disc_preferences RENAME TO disc_preferences_legacy`,
		`CREATE TABLE disc_preferences (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			mode TEXT NOT NULL CHECK(mode IN ('batch','quick','selective'))
		)`,
		`INSERT INTO disc_preferences(id,mode)
		 SELECT id,CASE WHEN mode IN ('batch','quick') THEN mode ELSE 'batch' END
		 FROM disc_preferences_legacy`,
		`DROP TABLE disc_preferences_legacy`,
	}
	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func migrateDiscExcluded(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "disc_jobs")
	if err != nil {
		return err
	}
	if columns["excluded"] {
		return nil
	}
	_, err = conn.ExecContext(context.Background(),
		`ALTER TABLE disc_jobs ADD COLUMN excluded INTEGER NOT NULL DEFAULT 0`)
	return err
}

func migrateDiscManifestPath(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "disc_jobs")
	if err != nil {
		return err
	}
	if columns["manifest_path"] {
		return nil
	}
	_, err = conn.ExecContext(context.Background(),
		`ALTER TABLE disc_jobs ADD COLUMN manifest_path TEXT NOT NULL DEFAULT ''`)
	return err
}

func tableColumns(conn *sql.Conn, table string) (map[string]bool, error) {
	rows, err := conn.QueryContext(context.Background(), `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, colType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, nil
}

func indexColumns(conn *sql.Conn, index string) (map[string]bool, error) {
	rows, err := conn.QueryContext(context.Background(), `PRAGMA index_info(`+index+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := make(map[string]bool)
	for rows.Next() {
		var sequence, columnID int
		var name string
		if err := rows.Scan(&sequence, &columnID, &name); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, nil
}

// migrateSeriesDetails adds the details_fetched_at column to existing
// databases. It is safe to execute every time the application starts.
func migrateSeriesDetails(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "series")
	if err != nil {
		return err
	}
	if columns["details_fetched_at"] {
		return nil
	}

	_, err = conn.ExecContext(context.Background(), `ALTER TABLE series ADD COLUMN details_fetched_at INTEGER`)
	return err
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func migrateJobEpisodeMetadata(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "jobs")
	if err != nil {
		return err
	}

	for _, column := range []string{"series_id", "season_number", "episode_number"} {
		if columns[column] {
			continue
		}
		if _, err := conn.ExecContext(context.Background(), `ALTER TABLE jobs ADD COLUMN `+column+` INTEGER`); err != nil {
			return err
		}
	}

	_, err = conn.ExecContext(context.Background(), `
		UPDATE jobs
		SET series_id=(
				SELECT e.series_id FROM episodes e WHERE e.episode_id=jobs.source_id
			),
			season_number=(
				SELECT e.season_number FROM episodes e WHERE e.episode_id=jobs.source_id
			),
			episode_number=(
				SELECT e.episode_num FROM episodes e WHERE e.episode_id=jobs.source_id
			)
		WHERE kind='episode'
		  AND (series_id IS NULL OR season_number IS NULL OR episode_number IS NULL)`)
	return err
}

func migrateJobQueueMetadata(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "jobs")
	if err != nil {
		return err
	}

	if !columns["queue_position"] {
		if _, err := conn.ExecContext(context.Background(), `ALTER TABLE jobs ADD COLUMN queue_position INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}

	}
	if !columns["phase"] {
		if _, err := conn.ExecContext(context.Background(), `ALTER TABLE jobs ADD COLUMN phase TEXT NOT NULL DEFAULT 'queued'`); err != nil {
			return err
		}
	}
	if !columns["phase_started_at"] {
		if _, err := conn.ExecContext(context.Background(), `ALTER TABLE jobs ADD COLUMN phase_started_at INTEGER`); err != nil {
			return err
		}
	}
	if !columns["overwrite_allowed"] {
		if _, err := conn.ExecContext(context.Background(), `ALTER TABLE jobs ADD COLUMN overwrite_allowed INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	_, err = conn.ExecContext(context.Background(), `
			UPDATE jobs
			SET queue_position=(
				SELECT COUNT(*) FROM jobs earlier
				WHERE earlier.created_at < jobs.created_at
				   OR (earlier.created_at = jobs.created_at AND earlier.id <= jobs.id)
			)
			WHERE queue_position=0`)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), `
			UPDATE jobs
			SET phase='completed'
			WHERE status='completed' AND phase='queued'`)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), `
			UPDATE jobs
			SET phase='download'
			WHERE status='active' AND phase='queued'`)
	return err
}

func migrateDiscMappingMetadata(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "disc_jobs")
	if err != nil {
		return err
	}
	for _, column := range []struct {
		name       string
		definition string
	}{
		{name: "parent_title", definition: `TEXT NOT NULL DEFAULT ''`},
		{name: "extra_scope", definition: `TEXT NOT NULL DEFAULT ''`},
		{name: "extra_category", definition: `TEXT NOT NULL DEFAULT ''`},
		{name: "recognition_json", definition: `TEXT NOT NULL DEFAULT ''`},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := conn.ExecContext(context.Background(),
			`ALTER TABLE disc_jobs ADD COLUMN `+column.name+` `+column.definition); err != nil {
			return err
		}
	}
	return nil
}

func migrateMediathekItemMapping(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "mediathek_items")
	if err != nil {
		return err
	}
	for _, column := range []struct {
		name       string
		definition string
	}{
		{name: "series_title", definition: `TEXT NOT NULL DEFAULT ''`},
		{name: "season_number", definition: `INTEGER`},
		{name: "episode_number", definition: `INTEGER`},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := conn.ExecContext(context.Background(),
			`ALTER TABLE mediathek_items ADD COLUMN `+column.name+` `+column.definition); err != nil {
			return err
		}
	}
	return nil
}

func migrateJobSourceMetadata(conn *sql.Conn) error {
	columns, err := tableColumns(conn, "jobs")
	if err != nil {
		return err
	}
	if !columns["source"] {
		if _, err := conn.ExecContext(context.Background(),
			`ALTER TABLE jobs ADD COLUMN source TEXT NOT NULL DEFAULT 'iptv' CHECK(source IN ('iptv','mediathek','disc'))`); err != nil {
			return err
		}
	}
	if !columns["content_type"] {
		if _, err := conn.ExecContext(context.Background(),
			`ALTER TABLE jobs ADD COLUMN content_type TEXT NOT NULL DEFAULT 'unknown' CHECK(content_type IN ('movie','series_episode','unknown'))`); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(context.Background(), `
		UPDATE jobs
		SET content_type=CASE kind WHEN 'vod' THEN 'movie' WHEN 'episode' THEN 'series_episode' ELSE 'unknown' END
		WHERE source='iptv' AND content_type='unknown'`); err != nil {
		return err
	}
	for _, part := range []string{"1", "2"} {
		oldSuffix := " - part" + part + ".mkv"
		newSuffix := " - pt" + part + ".mkv"
		if _, err := conn.ExecContext(context.Background(), `
			UPDATE jobs SET dest_path=REPLACE(dest_path, ?, ?)
			WHERE source='mediathek' AND dest_path LIKE '%' || ?`,
			oldSuffix, newSuffix, oldSuffix); err != nil {
			return err
		}
	}
	index, err := indexColumns(conn, "idx_jobs_active_unique")
	if err != nil {
		return err
	}
	if !index["source"] {
		if _, err := conn.ExecContext(context.Background(), `DROP INDEX IF EXISTS idx_jobs_active_unique`); err != nil {
			return err
		}
		if _, err := conn.ExecContext(context.Background(), `
			CREATE UNIQUE INDEX idx_jobs_active_unique
			ON jobs(source,kind,source_id) WHERE status IN ('pending','active')`); err != nil {
			return err
		}
	}
	_, err = conn.ExecContext(context.Background(),
		`CREATE INDEX IF NOT EXISTS idx_jobs_source_status ON jobs(source,status)`)
	return err
}
