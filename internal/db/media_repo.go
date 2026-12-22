package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"media-indexer/internal/model"
)

const selectMediaColumns = `
	id,
	library_id,
	media_type,
	COALESCE(folder_name, ''),
	COALESCE(folder_path, ''),
	COALESCE(external_source, ''),
	COALESCE(external_id, ''),
	COALESCE(external_url, ''),
	COALESCE(title, ''),
	COALESCE(title_english, ''),
	COALESCE(title_native, ''),
	COALESCE(description, ''),
	COALESCE(unit_count, 0),
	COALESCE(score, 0),
	COALESCE(year, 0),
	COALESCE(status, ''),
	COALESCE(extra_json, '{}'),
	COALESCE(cover_url, ''),
	CASE WHEN cover_blob IS NOT NULL AND length(cover_blob) > 0 THEN 1 ELSE 0 END AS has_cover,
	COALESCE(CAST(last_updated AS TEXT), '')
`

// MediaRepository encapsulates all SQLite operations for media_items, meta_items, and media_files.
type MediaRepository struct {
	db *sql.DB
}

// NewMediaRepository creates a MediaRepository backed by dbConn.
func NewMediaRepository(dbConn *sql.DB) *MediaRepository {
	return &MediaRepository{db: dbConn}
}

// DB returns the underlying *sql.DB handle.
func (r *MediaRepository) DB() *sql.DB {
	if r == nil {
		return nil
	}
	return r.db
}

// Close closes the underlying database connection.
func (r *MediaRepository) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMediaItem(scanner rowScanner) (model.MediaItem, error) {
	var m model.MediaItem
	var mediaTypeStr string
	var extraJSON string
	var hasCoverInt int
	err := scanner.Scan(
		&m.ID,
		&m.LibraryID,
		&mediaTypeStr,
		&m.FolderName,
		&m.FolderPath,
		&m.ExternalSource,
		&m.ExternalID,
		&m.ExternalURL,
		&m.Title,
		&m.TitleEnglish,
		&m.TitleNative,
		&m.Description,
		&m.UnitCount,
		&m.Score,
		&m.Year,
		&m.Status,
		&extraJSON,
		&m.CoverURL,
		&hasCoverInt,
		&m.LastUpdated,
	)
	if err != nil {
		return model.MediaItem{}, err
	}
	m.MediaType = model.MediaType(mediaTypeStr)
	m.HasCover = hasCoverInt == 1
	if strings.TrimSpace(extraJSON) != "" && extraJSON != "{}" {
		_ = json.Unmarshal([]byte(extraJSON), &m.Extra)
	}
	return m, nil
}

func marshalExtra(extra map[string]any) string {
	if len(extra) == 0 {
		return "{}"
	}
	b, err := json.Marshal(extra)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ListByLibrary returns all media items belonging to libraryID (or all libraries when libraryID == 0).
func (r *MediaRepository) ListByLibrary(ctx context.Context, libraryID int64) ([]model.MediaItem, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if libraryID > 0 {
		rows, err = r.db.QueryContext(ctx, `SELECT `+selectMediaColumns+` FROM media_items WHERE library_id = ? ORDER BY LOWER(folder_name) ASC`, libraryID)
	} else {
		rows, err = r.db.QueryContext(ctx, `SELECT `+selectMediaColumns+` FROM media_items ORDER BY LOWER(folder_name) ASC`)
	}
	if err != nil {
		return nil, fmt.Errorf("Medienabfrage fehlgeschlagen: %w", err)
	}
	defer rows.Close()

	var result []model.MediaItem
	for rows.Next() {
		item, scanErr := scanMediaItem(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("Medieneintrag konnte nicht gelesen werden: %w", scanErr)
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Medieneinträge: %w", err)
	}
	if len(result) == 0 {
		return result, nil
	}

	metaMap, err := r.loadAllMetaItems(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	for i := range result {
		if items, ok := metaMap[result[i].ID]; ok {
			result[i].MetaItems = items
		}
	}
	return result, nil
}

// ListByLibraryForUser returns all media items for libraryID (0 = all) with userID's personal watch state attached.
func (r *MediaRepository) ListByLibraryForUser(ctx context.Context, libraryID, userID int64) ([]model.MediaItem, error) {
	list, err := r.ListByLibrary(ctx, libraryID)
	if err != nil || len(list) == 0 || userID <= 0 {
		return list, err
	}
	states, err := listMediaStatesByUser(ctx, r.db, userID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if st, ok := states[list[i].ID]; ok {
			stCopy := st
			list[i].UserState = &stCopy
		}
	}
	return list, nil
}

// GetByID returns a single media item by primary key id.
func (r *MediaRepository) GetByID(ctx context.Context, id int64) (*model.MediaItem, error) {
	m, err := scanMediaItem(r.db.QueryRowContext(ctx, `SELECT `+selectMediaColumns+` FROM media_items WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	items, err := r.loadMetaItemsByMediaID(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	m.MetaItems = items
	return &m, nil
}

// GetByIDForUser returns a single media item with userID's personal state attached.
func (r *MediaRepository) GetByIDForUser(ctx context.Context, id, userID int64) (*model.MediaItem, error) {
	m, err := r.GetByID(ctx, id)
	if err != nil || userID <= 0 {
		return m, err
	}
	st, err := getMediaState(ctx, r.db, userID, id)
	if err != nil {
		return nil, err
	}
	m.UserState = st
	return m, nil
}

// GetByFolderName returns a media item matching libraryID and folderName.
func (r *MediaRepository) GetByFolderName(ctx context.Context, libraryID int64, folderName string) (*model.MediaItem, error) {
	m, err := scanMediaItem(r.db.QueryRowContext(
		ctx,
		`SELECT `+selectMediaColumns+` FROM media_items WHERE library_id = ? AND folder_name = ?`,
		libraryID,
		folderName,
	))
	if err != nil {
		return nil, err
	}
	items, err := r.loadMetaItemsByMediaID(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	m.MetaItems = items
	return &m, nil
}

// GetCoverBlob returns the stored cover bytes for the media item with id.
func (r *MediaRepository) GetCoverBlob(ctx context.Context, id int64) ([]byte, error) {
	var blob []byte
	err := r.db.QueryRowContext(ctx, `SELECT cover_blob FROM media_items WHERE id = ?`, id).Scan(&blob)
	if err != nil {
		return nil, err
	}
	if len(blob) == 0 {
		return nil, sql.ErrNoRows
	}
	return blob, nil
}

// Upsert inserts or updates a media item keyed by (library_id, folder_name).
// Existing cover_blob is preserved if coverBlob is empty.
// If item.MetaItems is non-nil, its meta-item associations are replaced atomically.
func (r *MediaRepository) Upsert(ctx context.Context, item *model.MediaItem, coverBlob []byte) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("Transaktion konnte nicht gestartet werden: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	query := `
		INSERT INTO media_items (
			library_id, media_type, folder_name, folder_path,
			external_source, external_id, external_url,
			title, title_english, title_native, description,
			unit_count, score, year, status, extra_json,
			cover_url, cover_blob, last_updated
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(library_id, folder_name) DO UPDATE SET
			media_type = excluded.media_type,
			folder_path = excluded.folder_path,
			external_source = excluded.external_source,
			external_id = excluded.external_id,
			external_url = excluded.external_url,
			title = excluded.title,
			title_english = excluded.title_english,
			title_native = excluded.title_native,
			description = excluded.description,
			unit_count = excluded.unit_count,
			score = excluded.score,
			year = excluded.year,
			status = excluded.status,
			extra_json = excluded.extra_json,
			cover_url = excluded.cover_url,
			cover_blob = CASE
				WHEN excluded.cover_blob IS NOT NULL AND length(excluded.cover_blob) > 0 THEN excluded.cover_blob
				ELSE media_items.cover_blob
			END,
			last_updated = CURRENT_TIMESTAMP
	`
	_, err = tx.ExecContext(
		ctx,
		query,
		item.LibraryID,
		string(item.MediaType),
		item.FolderName,
		item.FolderPath,
		item.ExternalSource,
		item.ExternalID,
		item.ExternalURL,
		item.Title,
		item.TitleEnglish,
		item.TitleNative,
		item.Description,
		item.UnitCount,
		item.Score,
		item.Year,
		item.Status,
		marshalExtra(item.Extra),
		item.CoverURL,
		coverBlob,
	)
	if err != nil {
		return fmt.Errorf("Eintrag '%s' konnte nicht gespeichert werden: %w", item.FolderName, err)
	}

	if item.MetaItems != nil {
		var mediaID int64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id FROM media_items WHERE library_id = ? AND folder_name = ?`,
			item.LibraryID,
			item.FolderName,
		).Scan(&mediaID); err != nil {
			return fmt.Errorf("Medien-ID konnte nicht ermittelt werden: %w", err)
		}
		if err := replaceMetaItemsTx(ctx, tx, mediaID, item.MetaItems); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("Speichern konnte nicht bestätigt werden: %w", err)
	}
	return nil
}

// UpdateFolderPath updates only folder_path and last_updated for (libraryID, folderName).
func (r *MediaRepository) UpdateFolderPath(ctx context.Context, libraryID int64, folderName, newPath string) error {
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE media_items SET folder_path = ?, last_updated = CURRENT_TIMESTAMP WHERE library_id = ? AND folder_name = ?`,
		newPath,
		libraryID,
		folderName,
	)
	if err != nil {
		return fmt.Errorf("Ordnerpfad konnte nicht aktualisiert werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateCoverBlob updates cover_blob and last_updated for media item id.
func (r *MediaRepository) UpdateCoverBlob(ctx context.Context, id int64, coverBlob []byte) error {
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE media_items SET cover_blob = ?, last_updated = CURRENT_TIMESTAMP WHERE id = ?`,
		coverBlob,
		id,
	)
	if err != nil {
		return fmt.Errorf("Cover konnte nicht aktualisiert werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateFileThumbnailPath updates thumbnail_path for a single indexed file.
func (r *MediaRepository) UpdateFileThumbnailPath(ctx context.Context, mediaItemID, fileID int64, thumbPath string) error {
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE media_files SET thumbnail_path = ? WHERE id = ? AND media_item_id = ?`,
		thumbPath,
		fileID,
		mediaItemID,
	)
	if err != nil {
		return fmt.Errorf("Thumbnail-Pfad konnte nicht aktualisiert werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ReplaceMetaItems replaces all meta-item associations for mediaItemID and updates last_updated.
func (r *MediaRepository) ReplaceMetaItems(ctx context.Context, mediaItemID int64, items []model.MetaItem) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("Transaktion konnte nicht gestartet werden: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := replaceMetaItemsTx(ctx, tx, mediaItemID, items); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE media_items SET last_updated = CURRENT_TIMESTAMP WHERE id = ?`, mediaItemID); err != nil {
		return fmt.Errorf("Zeitstempel konnte nicht aktualisiert werden: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("Meta-Items konnten nicht gespeichert werden: %w", err)
	}
	return nil
}

// ListVisibleMetaItemCounts returns all non-hidden meta items and their counts (scoped to libraryID if > 0).
func (r *MediaRepository) ListVisibleMetaItemCounts(ctx context.Context, libraryID int64) ([]model.MetaItemCount, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if libraryID > 0 {
		rows, err = r.db.QueryContext(ctx, `
			SELECT mi.type, mi.name, COUNT(DISTINCT mmi.media_item_id) AS cnt
			FROM meta_items mi
			JOIN media_meta_items mmi ON mmi.meta_item_id = mi.id
			JOIN media_items m ON m.id = mmi.media_item_id
			WHERE m.library_id = ? AND mmi.hidden = 0
			GROUP BY mi.id, mi.type, mi.name
			ORDER BY CASE mi.type WHEN 'genre' THEN 0 ELSE 1 END, cnt DESC, LOWER(mi.name) ASC
		`, libraryID)
	} else {
		rows, err = r.db.QueryContext(ctx, `
			SELECT mi.type, mi.name, COUNT(DISTINCT mmi.media_item_id) AS cnt
			FROM meta_items mi
			JOIN media_meta_items mmi ON mmi.meta_item_id = mi.id
			WHERE mmi.hidden = 0
			GROUP BY mi.id, mi.type, mi.name
			ORDER BY CASE mi.type WHEN 'genre' THEN 0 ELSE 1 END, cnt DESC, LOWER(mi.name) ASC
		`)
	}
	if err != nil {
		return nil, fmt.Errorf("Meta-Items konnten nicht abgefragt werden: %w", err)
	}
	defer rows.Close()

	var counts []model.MetaItemCount
	for rows.Next() {
		var mc model.MetaItemCount
		if err := rows.Scan(&mc.Type, &mc.Name, &mc.Count); err != nil {
			return nil, fmt.Errorf("Meta-Item-Zähler konnte nicht gelesen werden: %w", err)
		}
		counts = append(counts, mc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Meta-Items: %w", err)
	}
	return counts, nil
}

// ReplaceFiles replaces all scanned files for mediaItemID inside a transaction.
func (r *MediaRepository) ReplaceFiles(ctx context.Context, mediaItemID int64, files []model.MediaFile) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("Transaktion konnte nicht gestartet werden: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_files WHERE media_item_id = ?`, mediaItemID); err != nil {
		return fmt.Errorf("bestehende Dateien konnten nicht zurückgesetzt werden: %w", err)
	}

	if len(files) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO media_files (
				media_item_id, file_kind, file_name, relative_path, file_path, season_number, sort_index, file_size, thumbnail_path, last_seen
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		`)
		if err != nil {
			return fmt.Errorf("Datei-Statement fehlgeschlagen: %w", err)
		}
		defer stmt.Close()

		for _, f := range files {
			kind := strings.TrimSpace(f.FileKind)
			if kind == "" {
				kind = "video"
			}
			if _, err := stmt.ExecContext(
				ctx,
				mediaItemID,
				kind,
				f.FileName,
				f.RelativePath,
				f.FilePath,
				f.SeasonNumber,
				f.SortIndex,
				f.FileSize,
				f.ThumbnailPath,
			); err != nil {
				return fmt.Errorf("Datei '%s' konnte nicht gespeichert werden: %w", f.RelativePath, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("Dateien konnten nicht gespeichert werden: %w", err)
	}
	return nil
}

// ListFilesByMediaID returns all recorded files for mediaItemID ordered by sort_index and relative_path.
func (r *MediaRepository) ListFilesByMediaID(ctx context.Context, mediaItemID int64) ([]model.MediaFile, error) {
	query := `
		SELECT
			id,
			media_item_id,
			COALESCE(file_kind, 'video'),
			COALESCE(file_name, ''),
			COALESCE(relative_path, ''),
			COALESCE(file_path, ''),
			COALESCE(season_number, 0),
			COALESCE(sort_index, 0),
			COALESCE(file_size, 0),
			COALESCE(thumbnail_path, ''),
			COALESCE(CAST(last_seen AS TEXT), '')
		FROM media_files
		WHERE media_item_id = ?
		ORDER BY CASE WHEN season_number > 0 OR sort_index > 0 THEN 0 ELSE 1 END, season_number ASC, sort_index ASC, LOWER(relative_path) ASC
	`
	rows, err := r.db.QueryContext(ctx, query, mediaItemID)
	if err != nil {
		return nil, fmt.Errorf("Dateien konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	var files []model.MediaFile
	for rows.Next() {
		var f model.MediaFile
		if err := rows.Scan(
			&f.ID,
			&f.MediaItemID,
			&f.FileKind,
			&f.FileName,
			&f.RelativePath,
			&f.FilePath,
			&f.SeasonNumber,
			&f.SortIndex,
			&f.FileSize,
			&f.ThumbnailPath,
			&f.LastSeen,
		); err != nil {
			return nil, fmt.Errorf("Datei konnte nicht gelesen werden: %w", err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Dateien: %w", err)
	}
	return files, nil
}

// GetFileByID returns a single indexed media file scoped to a media item.
func (r *MediaRepository) GetFileByID(ctx context.Context, mediaItemID, fileID int64) (*model.MediaFile, error) {
	var f model.MediaFile
	err := r.db.QueryRowContext(ctx, `
SELECT
	id,
	media_item_id,
	COALESCE(file_kind, 'video'),
	COALESCE(file_name, ''),
	COALESCE(relative_path, ''),
	COALESCE(file_path, ''),
	COALESCE(season_number, 0),
	COALESCE(sort_index, 0),
	COALESCE(file_size, 0),
	COALESCE(thumbnail_path, ''),
	COALESCE(CAST(last_seen AS TEXT), '')
FROM media_files
WHERE id = ? AND media_item_id = ?
`, fileID, mediaItemID).Scan(
		&f.ID,
		&f.MediaItemID,
		&f.FileKind,
		&f.FileName,
		&f.RelativePath,
		&f.FilePath,
		&f.SeasonNumber,
		&f.SortIndex,
		&f.FileSize,
		&f.ThumbnailPath,
		&f.LastSeen,
	)
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// DeleteByID removes the media item with id.
func (r *MediaRepository) DeleteByID(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM media_items WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("Eintrag konnte nicht gelöscht werden: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteByFolderNames removes all media items in libraryID matching folderNames in a single transaction.
func (r *MediaRepository) DeleteByFolderNames(ctx context.Context, libraryID int64, folderNames []string) (int64, error) {
	if len(folderNames) == 0 {
		return 0, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("Transaktion konnte nicht gestartet werden: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	placeholders := make([]string, len(folderNames))
	args := make([]any, 0, len(folderNames)+1)
	args = append(args, libraryID)
	for i, name := range folderNames {
		placeholders[i] = "?"
		args = append(args, name)
	}

	query := fmt.Sprintf(`DELETE FROM media_items WHERE library_id = ? AND folder_name IN (%s)`, strings.Join(placeholders, ","))
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("Einträge konnten nicht gelöscht werden: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("Löschen konnte nicht bestätigt werden: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

func (r *MediaRepository) loadAllMetaItems(ctx context.Context, libraryID int64) (map[int64][]model.MetaItem, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if libraryID > 0 {
		rows, err = r.db.QueryContext(ctx, `
			SELECT mmi.media_item_id, mi.id, mi.type, mi.name, mmi.hidden
			FROM media_meta_items mmi
			JOIN meta_items mi ON mi.id = mmi.meta_item_id
			JOIN media_items m ON m.id = mmi.media_item_id
			WHERE m.library_id = ?
			ORDER BY CASE mi.type WHEN 'genre' THEN 0 ELSE 1 END, LOWER(mi.name) ASC
		`, libraryID)
	} else {
		rows, err = r.db.QueryContext(ctx, `
			SELECT mmi.media_item_id, mi.id, mi.type, mi.name, mmi.hidden
			FROM media_meta_items mmi
			JOIN meta_items mi ON mi.id = mmi.meta_item_id
			ORDER BY CASE mi.type WHEN 'genre' THEN 0 ELSE 1 END, LOWER(mi.name) ASC
		`)
	}
	if err != nil {
		return nil, fmt.Errorf("Meta-Items konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	result := make(map[int64][]model.MetaItem)
	for rows.Next() {
		var mediaID int64
		var item model.MetaItem
		var hiddenInt int
		if err := rows.Scan(&mediaID, &item.ID, &item.Type, &item.Name, &hiddenInt); err != nil {
			return nil, fmt.Errorf("Meta-Item konnte nicht gelesen werden: %w", err)
		}
		item.Hidden = hiddenInt == 1
		result[mediaID] = append(result[mediaID], item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Meta-Items: %w", err)
	}
	return result, nil
}

func (r *MediaRepository) loadMetaItemsByMediaID(ctx context.Context, mediaID int64) ([]model.MetaItem, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT mi.id, mi.type, mi.name, mmi.hidden
		FROM media_meta_items mmi
		JOIN meta_items mi ON mi.id = mmi.meta_item_id
		WHERE mmi.media_item_id = ?
		ORDER BY CASE mi.type WHEN 'genre' THEN 0 ELSE 1 END, LOWER(mi.name) ASC
	`, mediaID)
	if err != nil {
		return nil, fmt.Errorf("Meta-Items konnten nicht geladen werden: %w", err)
	}
	defer rows.Close()

	var items []model.MetaItem
	for rows.Next() {
		var item model.MetaItem
		var hiddenInt int
		if err := rows.Scan(&item.ID, &item.Type, &item.Name, &hiddenInt); err != nil {
			return nil, fmt.Errorf("Meta-Item konnte nicht gelesen werden: %w", err)
		}
		item.Hidden = hiddenInt == 1
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Fehler beim Iterieren der Meta-Items: %w", err)
	}
	return items, nil
}

func replaceMetaItemsTx(ctx context.Context, tx *sql.Tx, mediaID int64, items []model.MetaItem) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM media_meta_items WHERE media_item_id = ?`, mediaID); err != nil {
		return fmt.Errorf("bestehende Meta-Items konnten nicht zurückgesetzt werden: %w", err)
	}

	for _, item := range items {
		itemType := strings.TrimSpace(item.Type)
		itemName := strings.TrimSpace(item.Name)
		if itemType == "" || itemName == "" {
			continue
		}

		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta_items (type, name) VALUES (?, ?)`, itemType, itemName); err != nil {
			return fmt.Errorf("Meta-Item '%s' konnte nicht angelegt werden: %w", itemName, err)
		}

		var metaID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM meta_items WHERE type = ? AND name = ? COLLATE NOCASE`, itemType, itemName).Scan(&metaID); err != nil {
			return fmt.Errorf("Meta-Item-ID für '%s' nicht gefunden: %w", itemName, err)
		}

		hiddenInt := 0
		if item.Hidden {
			hiddenInt = 1
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT OR REPLACE INTO media_meta_items (media_item_id, meta_item_id, hidden) VALUES (?, ?, ?)`,
			mediaID,
			metaID,
			hiddenInt,
		); err != nil {
			return fmt.Errorf("Meta-Item-Zuordnung für '%s' fehlgeschlagen: %w", itemName, err)
		}
	}
	return nil
}
