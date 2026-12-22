package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"anime-indexer/internal/model"
)

// LibraryRepository encapsulates CRUD operations for configured media libraries in SQLite.
type LibraryRepository struct {
	db *sql.DB
}

// NewLibraryRepository creates a LibraryRepository backed by dbConn.
func NewLibraryRepository(dbConn *sql.DB) *LibraryRepository {
	return &LibraryRepository{db: dbConn}
}

const selectLibraryColumns = `
	id,
	name,
	media_type,
	provider,
	root_path,
	COALESCE(client_root_path, ''),
	COALESCE(client_path_separator, ''),
	COALESCE(custom_actions_json, '[]'),
	COALESCE(CAST(created_at AS TEXT), '')
`

func scanLibrary(scanner rowScanner) (model.Library, error) {
	var lib model.Library
	var mediaTypeStr string
	var actionsJSON string
	err := scanner.Scan(
		&lib.ID,
		&lib.Name,
		&mediaTypeStr,
		&lib.Provider,
		&lib.RootPath,
		&lib.ClientRootPath,
		&lib.ClientPathSeparator,
		&actionsJSON,
		&lib.CreatedAt,
	)
	if err != nil {
		return model.Library{}, err
	}
	lib.MediaType = model.MediaType(mediaTypeStr)
	if strings.TrimSpace(actionsJSON) != "" {
		_ = json.Unmarshal([]byte(actionsJSON), &lib.CustomActions)
	}
	return lib, nil
}

func marshalActions(actions []model.CustomAction) string {
	if len(actions) == 0 {
		return "[]"
	}
	b, err := json.Marshal(actions)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// Create inserts a new library and returns the stored Library with its generated ID.
func (r *LibraryRepository) Create(ctx context.Context, lib model.Library) (*model.Library, error) {
	name := strings.TrimSpace(lib.Name)
	if name == "" {
		return nil, errors.New("Bibliotheksname darf nicht leer sein")
	}
	if !model.ValidMediaType(string(lib.MediaType)) {
		return nil, fmt.Errorf("ungültiger Medientyp: %s", lib.MediaType)
	}
	provider := strings.TrimSpace(lib.Provider)
	if provider == "" {
		return nil, errors.New("Provider darf nicht leer sein")
	}
	root := strings.TrimSpace(lib.RootPath)
	if root == "" {
		return nil, errors.New("Verzeichnispfad darf nicht leer sein")
	}

	res, err := r.db.ExecContext(
		ctx,
		`INSERT INTO libraries (name, media_type, provider, root_path, client_root_path, client_path_separator, custom_actions_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		name,
		string(lib.MediaType),
		provider,
		root,
		strings.TrimSpace(lib.ClientRootPath),
		strings.TrimSpace(lib.ClientPathSeparator),
		marshalActions(lib.CustomActions),
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("Eine Bibliothek mit dem Namen '%s' existiert bereits", name)
		}
		return nil, fmt.Errorf("Bibliothek konnte nicht angelegt werden: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return r.GetByName(ctx, name)
	}
	return r.GetByID(ctx, id)
}

// Update updates an existing library's settings (name, provider, paths, custom actions).
func (r *LibraryRepository) Update(ctx context.Context, lib model.Library) error {
	name := strings.TrimSpace(lib.Name)
	if name == "" {
		return errors.New("Bibliotheksname darf nicht leer sein")
	}
	if !model.ValidMediaType(string(lib.MediaType)) {
		return fmt.Errorf("ungültiger Medientyp: %s", lib.MediaType)
	}
	provider := strings.TrimSpace(lib.Provider)
	if provider == "" {
		return errors.New("Provider darf nicht leer sein")
	}
	root := strings.TrimSpace(lib.RootPath)
	if root == "" {
		return errors.New("Verzeichnispfad darf nicht leer sein")
	}

	res, err := r.db.ExecContext(
		ctx,
		`UPDATE libraries
		 SET name = ?, media_type = ?, provider = ?, root_path = ?, client_root_path = ?, client_path_separator = ?, custom_actions_json = ?
		 WHERE id = ?`,
		name,
		string(lib.MediaType),
		provider,
		root,
		strings.TrimSpace(lib.ClientRootPath),
		strings.TrimSpace(lib.ClientPathSeparator),
		marshalActions(lib.CustomActions),
		lib.ID,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return fmt.Errorf("Eine Bibliothek mit dem Namen '%s' existiert bereits", name)
		}
		return fmt.Errorf("Bibliothek konnte nicht aktualisiert werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteByID removes a library and cascades to its media items, files, and user states.
func (r *LibraryRepository) DeleteByID(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM libraries WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("Bibliothek konnte nicht gelöscht werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetByID retrieves a library by id.
func (r *LibraryRepository) GetByID(ctx context.Context, id int64) (*model.Library, error) {
	lib, err := scanLibrary(r.db.QueryRowContext(ctx, `SELECT `+selectLibraryColumns+` FROM libraries WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &lib, nil
}

// GetByName retrieves a library case-insensitively by name.
func (r *LibraryRepository) GetByName(ctx context.Context, name string) (*model.Library, error) {
	lib, err := scanLibrary(r.db.QueryRowContext(ctx, `SELECT `+selectLibraryColumns+` FROM libraries WHERE name = ? COLLATE NOCASE`, strings.TrimSpace(name)))
	if err != nil {
		return nil, err
	}
	return &lib, nil
}

// ListAll returns all configured libraries ordered alphabetically by name.
func (r *LibraryRepository) ListAll(ctx context.Context) ([]model.Library, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+selectLibraryColumns+` FROM libraries ORDER BY LOWER(name) ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("Bibliotheken konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	var libs []model.Library
	for rows.Next() {
		lib, err := scanLibrary(rows)
		if err != nil {
			return nil, fmt.Errorf("Bibliothek konnte nicht gelesen werden: %w", err)
		}
		libs = append(libs, lib)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Bibliotheken: %w", err)
	}
	return libs, nil
}
