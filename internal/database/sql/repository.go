package sql

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// MediaRecord mirrors the SQLite media table row.
type MediaRecord struct {
	FileID    string
	FileRef   string
	FileName  string
	FileSize  int64
	Size      string
	FileType  string
	MimeType  string
	Caption   string
	DateSaved time.Time
}

// MediaRepository provides read access to the runtime SQLite media cache.
type MediaRepository struct {
	dbManager *DBManager
}

// NewMediaRepository creates a new SQLite MediaRepository.
func NewMediaRepository(dbManager *DBManager) *MediaRepository {
	return &MediaRepository{dbManager: dbManager}
}

// GetFileDetails retrieves a single file record by its file_id (fast indexed lookup: <0.5ms).
func (r *MediaRepository) GetFileDetails(ctx context.Context, fileID string) (*MediaRecord, error) {
	if r.dbManager == nil || r.dbManager.DB() == nil || fileID == "" {
		return nil, nil
	}

	query := `
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		WHERE file_id = ?
		LIMIT 1;
	`

	row := r.dbManager.DB().QueryRowContext(ctx, query, fileID)

	var rec MediaRecord
	var dateSaved sql.NullTime

	err := row.Scan(
		&rec.FileID,
		&rec.FileRef,
		&rec.FileName,
		&rec.FileSize,
		&rec.Size,
		&rec.FileType,
		&rec.MimeType,
		&rec.Caption,
		&dateSaved,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to fetch file details for %s: %w", fileID, err)
	}

	if dateSaved.Valid {
		rec.DateSaved = dateSaved.Time
	}

	return &rec, nil
}

// Count returns the number of media rows in SQLite.
func (r *MediaRepository) Count(ctx context.Context) (int64, error) {
	if r.dbManager == nil || r.dbManager.DB() == nil {
		return 0, nil
	}
	row := r.dbManager.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM media;")
	var count int64
	err := row.Scan(&count)
	return count, err
}

// GetLatestFiles returns the most recently indexed media files up to limit.
func (r *MediaRepository) GetLatestFiles(ctx context.Context, limit int) ([]MediaRecord, error) {
	if r.dbManager == nil || r.dbManager.DB() == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}

	query := `
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		ORDER BY date_saved DESC, rowid DESC
		LIMIT ?;
	`
	rows, err := r.dbManager.DB().QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed querying latest media files: %w", err)
	}
	defer rows.Close()

	var records []MediaRecord
	for rows.Next() {
		var rec MediaRecord
		var dateSaved sql.NullTime
		if err := rows.Scan(
			&rec.FileID,
			&rec.FileRef,
			&rec.FileName,
			&rec.FileSize,
			&rec.Size,
			&rec.FileType,
			&rec.MimeType,
			&rec.Caption,
			&dateSaved,
		); err != nil {
			return nil, fmt.Errorf("failed scanning media record: %w", err)
		}
		if dateSaved.Valid {
			rec.DateSaved = dateSaved.Time
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

// Search performs a basic substring search on the SQLite media table.
func (r *MediaRepository) Search(ctx context.Context, keyword string, limit, offset int) ([]MediaRecord, int64, error) {
	if r.dbManager == nil || r.dbManager.DB() == nil || keyword == "" {
		return nil, 0, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if offset < 0 {
		offset = 0
	}

	pattern := "%" + keyword + "%"

	// Count matching
	countRow := r.dbManager.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM media WHERE file_name LIKE ?;", pattern)
	var total int64
	if err := countRow.Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		WHERE file_name LIKE ?
		ORDER BY +date_saved DESC, file_name ASC
		LIMIT ? OFFSET ?;
	`

	rows, err := r.dbManager.DB().QueryContext(ctx, query, pattern, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var records []MediaRecord
	for rows.Next() {
		var rec MediaRecord
		var dateSaved sql.NullTime
		if err := rows.Scan(
			&rec.FileID,
			&rec.FileRef,
			&rec.FileName,
			&rec.FileSize,
			&rec.Size,
			&rec.FileType,
			&rec.MimeType,
			&rec.Caption,
			&dateSaved,
		); err != nil {
			return nil, 0, err
		}
		if dateSaved.Valid {
			rec.DateSaved = dateSaved.Time
		}
		records = append(records, rec)
	}

	return records, total, rows.Err()
}

// UpdateFileRef updates the cached file reference for a media record in the runtime SQLite database.
func (r *MediaRepository) UpdateFileRef(ctx context.Context, fileID string, fileRef string) error {
	if r.dbManager == nil || r.dbManager.DB() == nil || fileID == "" || fileRef == "" {
		return nil
	}
	return r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE media SET file_ref = ? WHERE file_id = ?", fileRef, fileID)
		return err
	})
}

// SaveMedia inserts or updates a media record in the runtime SQLite database.
func (r *MediaRepository) SaveMedia(ctx context.Context, rec MediaRecord) error {
	if r.dbManager == nil || r.dbManager.DB() == nil || rec.FileID == "" {
		return nil
	}
	if rec.DateSaved.IsZero() {
		rec.DateSaved = time.Now().UTC()
	}
	query := `INSERT OR REPLACE INTO media (file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);`
	return r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query,
			rec.FileID, rec.FileRef, rec.FileName, rec.FileSize, rec.Size, rec.FileType, rec.MimeType, rec.Caption, rec.DateSaved)
		return err
	})
}

// BulkSaveMedia efficiently inserts or replaces a batch of media records in SQLite
// using a single serialized atomic transaction.
func (r *MediaRepository) BulkSaveMedia(ctx context.Context, records []MediaRecord) error {
	if r.dbManager == nil || r.dbManager.DB() == nil || len(records) == 0 {
		return nil
	}

	return r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT OR REPLACE INTO media (file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);
		`)
		if err != nil {
			return fmt.Errorf("failed to prepare statement for BulkSaveMedia: %w", err)
		}
		defer stmt.Close()

		now := time.Now().UTC()
		for _, rec := range records {
			if rec.FileID == "" {
				continue
			}
			if rec.DateSaved.IsZero() {
				rec.DateSaved = now
			}
			if _, err := stmt.ExecContext(ctx,
				rec.FileID,
				rec.FileRef,
				rec.FileName,
				rec.FileSize,
				rec.Size,
				rec.FileType,
				rec.MimeType,
				rec.Caption,
				rec.DateSaved,
			); err != nil {
				return fmt.Errorf("failed executing BulkSaveMedia insert for %s: %w", rec.FileID, err)
			}
		}

		return nil
	})
}

// BulkCheckFiles checks which fileIDs exist in SQLite.
func (r *MediaRepository) BulkCheckFiles(ctx context.Context, fileIDs []string) (map[string]bool, error) {
	result := make(map[string]bool, len(fileIDs))
	for _, id := range fileIDs {
		result[id] = false
	}
	if r.dbManager == nil || r.dbManager.DB() == nil || len(fileIDs) == 0 {
		return result, nil
	}

	const chunkSize = 500
	for i := 0; i < len(fileIDs); i += chunkSize {
		end := i + chunkSize
		if end > len(fileIDs) {
			end = len(fileIDs)
		}
		chunk := fileIDs[i:end]

		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for j, id := range chunk {
			placeholders[j] = "?"
			args[j] = id
		}

		query := fmt.Sprintf("SELECT file_id FROM media WHERE file_id IN (%s);", strings.Join(placeholders, ","))
		rows, err := r.dbManager.DB().QueryContext(ctx, query, args...)
		if err != nil {
			return result, err
		}
		for rows.Next() {
			var fid string
			if err := rows.Scan(&fid); err == nil && fid != "" {
				result[fid] = true
			}
		}
		rows.Close()
	}

	return result, nil
}

// FileCheckItem represents identifier and metadata for duplicate checking.
type FileCheckItem struct {
	FileID   string
	FileName string
	FileSize int64
}

// GetFileByNameAndSize retrieves a media record by matching original file name and size in bytes.
func (r *MediaRepository) GetFileByNameAndSize(ctx context.Context, fileName string, fileSize int64) (*MediaRecord, error) {
	if r.dbManager == nil || r.dbManager.DB() == nil || fileName == "" || fileSize <= 0 {
		return nil, nil
	}

	query := `
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		WHERE file_name = ? AND file_size = ?
		LIMIT 1;
	`
	row := r.dbManager.DB().QueryRowContext(ctx, query, fileName, fileSize)
	var rec MediaRecord
	var dateSaved sql.NullTime
	err := row.Scan(
		&rec.FileID,
		&rec.FileRef,
		&rec.FileName,
		&rec.FileSize,
		&rec.Size,
		&rec.FileType,
		&rec.MimeType,
		&rec.Caption,
		&dateSaved,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to fetch file by name and size: %w", err)
	}
	if dateSaved.Valid {
		rec.DateSaved = dateSaved.Time
	}
	return &rec, nil
}

// BulkCheckMediaItems checks which items exist in SQLite by either file_id OR (file_name, file_size).
// Returns a map keyed by FileID with existence status (true = exists, false = new).
func (r *MediaRepository) BulkCheckMediaItems(ctx context.Context, items []FileCheckItem) (map[string]bool, error) {
	result := make(map[string]bool, len(items))
	if len(items) == 0 {
		return result, nil
	}
	for _, it := range items {
		result[it.FileID] = false
	}
	if r.dbManager == nil || r.dbManager.DB() == nil {
		return result, nil
	}

	// 1. First pass: check by file_id
	fileIDs := make([]string, 0, len(items))
	for _, it := range items {
		if it.FileID != "" {
			fileIDs = append(fileIDs, it.FileID)
		}
	}
	if len(fileIDs) > 0 {
		idMap, err := r.BulkCheckFiles(ctx, fileIDs)
		if err == nil {
			for fid, exists := range idMap {
				if exists {
					result[fid] = true
				}
			}
		}
	}

	// 2. Second pass: for any remaining unfound items, check by (file_name, file_size)
	var remaining []FileCheckItem
	for _, it := range items {
		if !result[it.FileID] && it.FileName != "" && it.FileSize > 0 {
			remaining = append(remaining, it)
		}
	}

	if len(remaining) == 0 {
		return result, nil
	}

	const batchSize = 50
	for i := 0; i < len(remaining); i += batchSize {
		end := i + batchSize
		if end > len(remaining) {
			end = len(remaining)
		}
		chunk := remaining[i:end]

		conds := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*2)
		for j, it := range chunk {
			conds[j] = "(file_name = ? AND file_size = ?)"
			args = append(args, it.FileName, it.FileSize)
		}

		query := fmt.Sprintf("SELECT file_name, file_size FROM media WHERE %s;", strings.Join(conds, " OR "))
		rows, err := r.dbManager.DB().QueryContext(ctx, query, args...)
		if err != nil {
			continue
		}

		matchedKeys := make(map[string]bool)
		for rows.Next() {
			var fn string
			var fs int64
			if scanErr := rows.Scan(&fn, &fs); scanErr == nil {
				matchedKeys[fmt.Sprintf("%s|%d", fn, fs)] = true
			}
		}
		rows.Close()

		for _, it := range chunk {
			if matchedKeys[fmt.Sprintf("%s|%d", it.FileName, it.FileSize)] {
				result[it.FileID] = true
			}
		}
	}

	return result, nil
}

// DeleteMedia deletes a single file by file_id from SQLite.
func (r *MediaRepository) DeleteMedia(ctx context.Context, fileID string) (int64, error) {
	if r == nil || r.dbManager == nil || r.dbManager.DB() == nil || strings.TrimSpace(fileID) == "" {
		return 0, nil
	}
	var affected int64
	err := r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM media WHERE file_id = ?;", fileID)
		if err != nil {
			return err
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	return affected, err
}

// DeleteByKeyword deletes SQLite media records matching keyword in file_name or caption.
func (r *MediaRepository) DeleteByKeyword(ctx context.Context, keyword string) (int64, error) {
	kw := strings.TrimSpace(keyword)
	if r == nil || r.dbManager == nil || r.dbManager.DB() == nil || kw == "" {
		return 0, nil
	}
	pat := "%" + kw + "%"
	var affected int64
	err := r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM media WHERE file_name LIKE ? OR caption LIKE ?;", pat, pat)
		if err != nil {
			return err
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	return affected, err
}

// DeleteAllMedia truncates all rows in the local SQLite media table.
func (r *MediaRepository) DeleteAllMedia(ctx context.Context) (int64, error) {
	if r == nil || r.dbManager == nil || r.dbManager.DB() == nil {
		return 0, nil
	}
	var affected int64
	err := r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM media;")
		if err != nil {
			return err
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	return affected, err
}

// DeleteDuplicates removes duplicate (file_name, file_size) rows in SQLite while keeping the newest record,
// and returns the list of removed file_ids so MongoDB shards can be cleaned as well.
func (r *MediaRepository) DeleteDuplicates(ctx context.Context) ([]string, error) {
	if r == nil || r.dbManager == nil || r.dbManager.DB() == nil {
		return nil, nil
	}
	rows, err := r.dbManager.DB().QueryContext(ctx, `
		SELECT file_id
		FROM media
		WHERE file_name != '' AND file_size > 0
		  AND rowid NOT IN (
			SELECT MAX(rowid)
			FROM media
			WHERE file_name != '' AND file_size > 0
			GROUP BY LOWER(file_name), file_size
		  );
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dupIDs []string
	for rows.Next() {
		var fid string
		if scanErr := rows.Scan(&fid); scanErr == nil && fid != "" {
			dupIDs = append(dupIDs, fid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(dupIDs) == 0 {
		return nil, nil
	}

	const batchSize = 200
	err = r.dbManager.ExecWrite(func(tx *sql.Tx) error {
		for i := 0; i < len(dupIDs); i += batchSize {
			end := i + batchSize
			if end > len(dupIDs) {
				end = len(dupIDs)
			}
			chunk := dupIDs[i:end]
			placeholders := make([]string, len(chunk))
			args := make([]any, len(chunk))
			for j, id := range chunk {
				placeholders[j] = "?"
				args[j] = id
			}
			q := fmt.Sprintf("DELETE FROM media WHERE file_id IN (%s);", strings.Join(placeholders, ","))
			if _, execErr := tx.ExecContext(ctx, q, args...); execErr != nil {
				return execErr
			}
		}
		return nil
	})
	return dupIDs, err
}
