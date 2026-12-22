package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"media-indexer/internal/model"
)

// UserRepository encapsulates all SQLite operations for user profiles and user-specific media state.
type UserRepository struct {
	db *sql.DB
}

// NewUserRepository creates a UserRepository backed by the given *sql.DB.
func NewUserRepository(dbConn *sql.DB) *UserRepository {
	return &UserRepository{db: dbConn}
}

// EnsureUser returns the user with username (case-insensitive), creating it if it does not yet exist.
func (r *UserRepository) EnsureUser(ctx context.Context, username, displayName string) (*model.User, error) {
	uname := strings.TrimSpace(username)
	if uname == "" {
		return nil, errors.New("Benutzername darf nicht leer sein")
	}
	dname := strings.TrimSpace(displayName)

	if _, err := r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO users (username, display_name) VALUES (?, ?)`,
		uname,
		dname,
	); err != nil {
		return nil, fmt.Errorf("Benutzer '%s' konnte nicht angelegt werden: %w", uname, err)
	}

	return r.GetByUsername(ctx, uname)
}

// CreateUser creates a new user profile and fails if the username already exists.
func (r *UserRepository) CreateUser(ctx context.Context, username, displayName string) (*model.User, error) {
	uname := strings.TrimSpace(username)
	if uname == "" {
		return nil, errors.New("Benutzername darf nicht leer sein")
	}
	dname := strings.TrimSpace(displayName)

	res, err := r.db.ExecContext(
		ctx,
		`INSERT INTO users (username, display_name) VALUES (?, ?)`,
		uname,
		dname,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("Benutzername '%s' existiert bereits", uname)
		}
		return nil, fmt.Errorf("Profil '%s' konnte nicht erstellt werden: %w", uname, err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return r.GetByUsername(ctx, uname)
	}
	return r.GetByID(ctx, id)
}

// GetByID retrieves a user profile by primary key id.
func (r *UserRepository) GetByID(ctx context.Context, id int64) (*model.User, error) {
	var u model.User
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, username, COALESCE(display_name, ''), COALESCE(CAST(created_at AS TEXT), '') FROM users WHERE id = ?`,
		id,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetByUsername retrieves a user profile case-insensitively by username.
func (r *UserRepository) GetByUsername(ctx context.Context, username string) (*model.User, error) {
	var u model.User
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, username, COALESCE(display_name, ''), COALESCE(CAST(created_at AS TEXT), '') FROM users WHERE username = ? COLLATE NOCASE`,
		strings.TrimSpace(username),
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// ListAll returns all user profiles sorted alphabetically by username.
func (r *UserRepository) ListAll(ctx context.Context) ([]model.User, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, username, COALESCE(display_name, ''), COALESCE(CAST(created_at AS TEXT), '') FROM users ORDER BY LOWER(username) ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("Benutzerliste konnte nicht geladen werden: %w", err)
	}
	defer rows.Close()

	var users []model.User
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("Benutzer konnte nicht gelesen werden: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Benutzer: %w", err)
	}
	return users, nil
}

// GetMediaState loads userID's state for mediaItemID, returning a default unwatched state if none exists yet.
func (r *UserRepository) GetMediaState(ctx context.Context, userID, mediaItemID int64) (*model.UserMediaState, error) {
	return getMediaState(ctx, r.db, userID, mediaItemID)
}

// UpsertMediaState inserts or updates a user's progress and favorite flag for a media item.
func (r *UserRepository) UpsertMediaState(ctx context.Context, state model.UserMediaState) error {
	if state.UserID <= 0 || state.MediaItemID <= 0 {
		return errors.New("ungültige Benutzer- oder Medien-ID")
	}
	if !model.ValidWatchStatus(string(state.WatchStatus)) {
		state.WatchStatus = model.WatchUnwatched
	}
	if state.ProgressCount < 0 {
		state.ProgressCount = 0
	}
	favInt := 0
	if state.IsFavorite {
		favInt = 1
	}

	query := `
		INSERT INTO user_media_state (
			user_id, media_item_id, watch_status, progress_count, is_favorite, notes, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, media_item_id) DO UPDATE SET
			watch_status = excluded.watch_status,
			progress_count = excluded.progress_count,
			is_favorite = excluded.is_favorite,
			notes = excluded.notes,
			updated_at = CURRENT_TIMESTAMP
	`
	if _, err := r.db.ExecContext(
		ctx,
		query,
		state.UserID,
		state.MediaItemID,
		string(state.WatchStatus),
		state.ProgressCount,
		favInt,
		state.Notes,
	); err != nil {
		return fmt.Errorf("Benutzerstatus konnte nicht gespeichert werden: %w", err)
	}
	return nil
}

// ListMediaStatesByUser loads all media states for userID keyed by mediaItemID.
func (r *UserRepository) ListMediaStatesByUser(ctx context.Context, userID int64) (map[int64]model.UserMediaState, error) {
	return listMediaStatesByUser(ctx, r.db, userID)
}

func getMediaState(ctx context.Context, dbConn *sql.DB, userID, mediaItemID int64) (*model.UserMediaState, error) {
	var st model.UserMediaState
	var statusStr string
	var favInt int
	err := dbConn.QueryRowContext(
		ctx,
		`SELECT user_id, media_item_id, watch_status, progress_count, is_favorite, COALESCE(notes, ''), COALESCE(CAST(updated_at AS TEXT), '')
		 FROM user_media_state WHERE user_id = ? AND media_item_id = ?`,
		userID,
		mediaItemID,
	).Scan(&st.UserID, &st.MediaItemID, &statusStr, &st.ProgressCount, &favInt, &st.Notes, &st.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &model.UserMediaState{
				UserID:      userID,
				MediaItemID: mediaItemID,
				WatchStatus: model.WatchUnwatched,
			}, nil
		}
		return nil, fmt.Errorf("Benutzerstatus konnte nicht geladen werden: %w", err)
	}
	st.WatchStatus = model.WatchStatus(statusStr)
	if !model.ValidWatchStatus(statusStr) {
		st.WatchStatus = model.WatchUnwatched
	}
	st.IsFavorite = favInt == 1
	return &st, nil
}

func listMediaStatesByUser(ctx context.Context, dbConn *sql.DB, userID int64) (map[int64]model.UserMediaState, error) {
	rows, err := dbConn.QueryContext(
		ctx,
		`SELECT user_id, media_item_id, watch_status, progress_count, is_favorite, COALESCE(notes, ''), COALESCE(CAST(updated_at AS TEXT), '')
		 FROM user_media_state WHERE user_id = ?`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("Benutzerstati konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	result := make(map[int64]model.UserMediaState)
	for rows.Next() {
		var st model.UserMediaState
		var statusStr string
		var favInt int
		if err := rows.Scan(&st.UserID, &st.MediaItemID, &statusStr, &st.ProgressCount, &favInt, &st.Notes, &st.UpdatedAt); err != nil {
			return nil, fmt.Errorf("Benutzerstatus konnte nicht gelesen werden: %w", err)
		}
		st.WatchStatus = model.WatchStatus(statusStr)
		if !model.ValidWatchStatus(statusStr) {
			st.WatchStatus = model.WatchUnwatched
		}
		st.IsFavorite = favInt == 1
		result[st.MediaItemID] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Benutzerstati: %w", err)
	}
	return result, nil
}
