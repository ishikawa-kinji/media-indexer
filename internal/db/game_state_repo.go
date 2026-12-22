package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"anime-indexer/internal/model"
)

// GameStateRepository manages per-user, per-client-device installation state for games in SQLite.
type GameStateRepository struct {
	db *sql.DB
}

// NewGameStateRepository constructs a GameStateRepository backed by database.
func NewGameStateRepository(database *sql.DB) *GameStateRepository {
	return &GameStateRepository{db: database}
}

func normalizeRepoDeviceID(deviceID string) string {
	trimmed := strings.TrimSpace(deviceID)
	if trimmed == "" {
		return model.DefaultClientDeviceID
	}
	return trimmed
}

// Get loads the installation state for (userID, deviceID, mediaItemID). Returns sql.ErrNoRows if unset.
func (r *GameStateRepository) Get(ctx context.Context, userID int64, deviceID string, mediaItemID int64) (*model.ClientGameState, error) {
	dev := normalizeRepoDeviceID(deviceID)
	var (
		st    model.ClientGameState
		rawSt string
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT user_id, device_id, media_item_id, install_state, COALESCE(install_path, ''), COALESCE(launch_path, ''), COALESCE(CAST(updated_at AS TEXT), '')
		FROM client_game_state
		WHERE user_id = ? AND device_id = ? AND media_item_id = ?
	`, userID, dev, mediaItemID).Scan(
		&st.UserID,
		&st.DeviceID,
		&st.MediaItemID,
		&rawSt,
		&st.InstallPath,
		&st.LaunchPath,
		&st.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	norm, ok := model.NormalizeGameInstallState(rawSt)
	if !ok {
		norm = model.GameNotInstalled
	}
	st.InstallState = norm
	return &st, nil
}

// ListByLibraryForClient loads all client game states keyed by media_item_id for (userID, deviceID).
// When libraryID == 0, states across all libraries are returned.
func (r *GameStateRepository) ListByLibraryForClient(ctx context.Context, libraryID, userID int64, deviceID string) (map[int64]model.ClientGameState, error) {
	dev := normalizeRepoDeviceID(deviceID)
	query := `
		SELECT g.user_id, g.device_id, g.media_item_id, g.install_state, COALESCE(g.install_path, ''), COALESCE(g.launch_path, ''), COALESCE(CAST(g.updated_at AS TEXT), '')
		FROM client_game_state g
		JOIN media_items m ON m.id = g.media_item_id
		WHERE g.user_id = ? AND g.device_id = ?`
	args := []any{userID, dev}
	if libraryID > 0 {
		query += ` AND m.library_id = ?`
		args = append(args, libraryID)
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("Client-Spielstatus konnte nicht geladen werden: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]model.ClientGameState)
	for rows.Next() {
		var (
			st    model.ClientGameState
			rawSt string
		)
		if scanErr := rows.Scan(
			&st.UserID,
			&st.DeviceID,
			&st.MediaItemID,
			&rawSt,
			&st.InstallPath,
			&st.LaunchPath,
			&st.UpdatedAt,
		); scanErr != nil {
			return nil, fmt.Errorf("Client-Spielstatus konnte nicht gelesen werden: %w", scanErr)
		}
		norm, ok := model.NormalizeGameInstallState(rawSt)
		if !ok {
			norm = model.GameNotInstalled
		}
		st.InstallState = norm
		out[st.MediaItemID] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Client-Spielstatus: %w", err)
	}
	return out, nil
}

// Upsert creates or updates the per-device installation state for a game.
func (r *GameStateRepository) Upsert(ctx context.Context, state model.ClientGameState) error {
	dev := normalizeRepoDeviceID(state.DeviceID)
	norm, ok := model.NormalizeGameInstallState(string(state.InstallState))
	if !ok {
		return fmt.Errorf("ungültiger Installationsstatus: %q", state.InstallState)
	}

	_, err := r.db.ExecContext(ctx, `
		INSERT INTO client_game_state (
			user_id, device_id, media_item_id, install_state, install_path, launch_path, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, device_id, media_item_id) DO UPDATE SET
			install_state = excluded.install_state,
			install_path  = excluded.install_path,
			launch_path   = excluded.launch_path,
			updated_at    = CURRENT_TIMESTAMP
	`,
		state.UserID,
		dev,
		state.MediaItemID,
		string(norm),
		strings.TrimSpace(state.InstallPath),
		strings.TrimSpace(state.LaunchPath),
	)
	if err != nil {
		return fmt.Errorf("Client-Spielstatus konnte nicht gespeichert werden: %w", err)
	}
	return nil
}

// ListDevicesForUser returns all known device IDs for userID (always starting with "default" when present or sorted alphabetically).
func (r *GameStateRepository) ListDevicesForUser(ctx context.Context, userID int64) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT device_id
		FROM client_game_state
		WHERE user_id = ?
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("Geräte konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	seen := map[string]bool{model.DefaultClientDeviceID: true}
	for rows.Next() {
		var dev string
		if scanErr := rows.Scan(&dev); scanErr != nil {
			return nil, scanErr
		}
		dev = normalizeRepoDeviceID(dev)
		seen[dev] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	devices := make([]string, 0, len(seen))
	for d := range seen {
		if d != model.DefaultClientDeviceID {
			devices = append(devices, d)
		}
	}
	sort.Slice(devices, func(i, j int) bool {
		return strings.ToLower(devices[i]) < strings.ToLower(devices[j])
	})
	return append([]string{model.DefaultClientDeviceID}, devices...), nil
}
