package db

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS libraries (
	id                    INTEGER PRIMARY KEY AUTOINCREMENT,
	name                  TEXT NOT NULL UNIQUE COLLATE NOCASE,
	media_type            TEXT NOT NULL,
	provider              TEXT NOT NULL,
	root_path             TEXT NOT NULL,
	client_root_path      TEXT NOT NULL DEFAULT '',
	client_path_separator TEXT NOT NULL DEFAULT '',
	custom_actions_json   TEXT NOT NULL DEFAULT '[]',
	created_at            TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS media_items (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	library_id      INTEGER NOT NULL,
	media_type      TEXT    NOT NULL,
	folder_name     TEXT    NOT NULL,
	folder_path     TEXT    NOT NULL DEFAULT '',
	external_source TEXT    NOT NULL DEFAULT '',
	external_id     TEXT    NOT NULL DEFAULT '',
	external_url    TEXT    NOT NULL DEFAULT '',
	title           TEXT    NOT NULL DEFAULT '',
	title_english   TEXT    NOT NULL DEFAULT '',
	title_native    TEXT    NOT NULL DEFAULT '',
	description     TEXT    NOT NULL DEFAULT '',
	unit_count      INTEGER NOT NULL DEFAULT 0,
	score           REAL    NOT NULL DEFAULT 0,
	year            INTEGER NOT NULL DEFAULT 0,
	status          TEXT    NOT NULL DEFAULT '',
	extra_json      TEXT    NOT NULL DEFAULT '{}',
	cover_url       TEXT    NOT NULL DEFAULT '',
	cover_blob      BLOB,
	last_updated    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(library_id, folder_name),
	FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_media_items_library
	ON media_items(library_id, folder_name);

CREATE TABLE IF NOT EXISTS meta_items (
	id   INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	name TEXT NOT NULL,
	UNIQUE(type, name COLLATE NOCASE)
);

CREATE TABLE IF NOT EXISTS media_meta_items (
	media_item_id INTEGER NOT NULL,
	meta_item_id  INTEGER NOT NULL,
	hidden        INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (media_item_id, meta_item_id),
	FOREIGN KEY (media_item_id) REFERENCES media_items(id) ON DELETE CASCADE,
	FOREIGN KEY (meta_item_id)  REFERENCES meta_items(id)  ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_media_meta_items_meta_hidden
	ON media_meta_items(meta_item_id, hidden);

CREATE TABLE IF NOT EXISTS media_files (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id  INTEGER NOT NULL,
	file_kind      TEXT    NOT NULL DEFAULT 'video',
	file_name      TEXT    NOT NULL,
	relative_path  TEXT    NOT NULL,
	file_path      TEXT    NOT NULL,
	season_number  INTEGER NOT NULL DEFAULT 0,
	sort_index     INTEGER NOT NULL DEFAULT 0,
	file_size      INTEGER NOT NULL DEFAULT 0,
	thumbnail_path TEXT    NOT NULL DEFAULT '',
	last_seen      TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(media_item_id, relative_path),
	FOREIGN KEY (media_item_id) REFERENCES media_items(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_media_files_item_sort
	ON media_files(media_item_id, sort_index, file_name);

CREATE TABLE IF NOT EXISTS users (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
	display_name  TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL DEFAULT '',
	created_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_media_state (
	user_id        INTEGER NOT NULL,
	media_item_id  INTEGER NOT NULL,
	watch_status   TEXT    NOT NULL DEFAULT 'unwatched',
	progress_count INTEGER NOT NULL DEFAULT 0,
	is_favorite    INTEGER NOT NULL DEFAULT 0,
	notes          TEXT    NOT NULL DEFAULT '',
	updated_at     TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, media_item_id),
	FOREIGN KEY (user_id)       REFERENCES users(id)       ON DELETE CASCADE,
	FOREIGN KEY (media_item_id) REFERENCES media_items(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_media_state_user_status
	ON user_media_state(user_id, watch_status);

CREATE TABLE IF NOT EXISTS client_game_state (
	user_id       INTEGER NOT NULL,
	device_id     TEXT    NOT NULL DEFAULT 'default',
	media_item_id INTEGER NOT NULL,
	install_state TEXT    NOT NULL DEFAULT 'not_installed',
	install_path  TEXT    NOT NULL DEFAULT '',
	launch_path   TEXT    NOT NULL DEFAULT '',
	updated_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, device_id, media_item_id),
	FOREIGN KEY (user_id)       REFERENCES users(id)       ON DELETE CASCADE,
	FOREIGN KEY (media_item_id) REFERENCES media_items(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_client_game_state_lookup
	ON client_game_state(user_id, device_id, install_state);`

// Open opens (or creates) the SQLite database at dbPath, enables WAL, busy_timeout,
// foreign keys, and initializes the multi-library schema.
func Open(dbPath string) (*sql.DB, error) {
	database, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("SQLite konnte nicht geöffnet werden: %w", err)
	}

	database.SetMaxOpenConns(1)

	if _, err := database.Exec("PRAGMA busy_timeout = 5000;"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("SQLite PRAGMA busy_timeout fehlgeschlagen: %w", err)
	}
	if _, err := database.Exec("PRAGMA journal_mode = WAL;"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("SQLite PRAGMA journal_mode fehlgeschlagen: %w", err)
	}
	if _, err := database.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("SQLite PRAGMA foreign_keys fehlgeschlagen: %w", err)
	}
	if _, err := database.Exec(schemaSQL); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("SQLite Schema-Initialisierung fehlgeschlagen: %w", err)
	}
	if err := migrateSchema(database); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("SQLite Schema-Migration fehlgeschlagen: %w", err)
	}

	return database, nil
}

func migrateSchema(database *sql.DB) error {
	cols := make(map[string]bool)
	rows, err := database.Query(`PRAGMA table_info(media_files);`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			dfltValue  sql.NullString
			primaryKey int
		)
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &primaryKey); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if !cols["season_number"] {
		if _, err := database.Exec(`ALTER TABLE media_files ADD COLUMN season_number INTEGER NOT NULL DEFAULT 0;`); err != nil {
			return err
		}
	}
	if !cols["thumbnail_path"] {
		if _, err := database.Exec(`ALTER TABLE media_files ADD COLUMN thumbnail_path TEXT NOT NULL DEFAULT '';`); err != nil {
			return err
		}
	}
	if _, err := database.Exec(`CREATE INDEX IF NOT EXISTS idx_media_files_item_season_sort ON media_files(media_item_id, season_number, sort_index, file_name);`); err != nil {
		return err
	}
	return nil
}
