package store

import (
	"context"
	"database/sql"
	"strings"

	"emosup/backend/internal/model"
)

// One order for pages, bulk selections and scheduler admission; always break ties.
const episodeOrder = "COALESCE(parsed_season,999), COALESCE(parsed_episode,999), source_file_name, id"

func (s *FileStore) SchedulingTasks(ctx context.Context) ([]model.Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,status,paused,source_file_size,dl_total_bytes,dl_completed_bytes FROM tasks
		WHERE status IN ('saving','upload_pending','queued','downloading')
		ORDER BY CASE status WHEN 'saving' THEN 0 WHEN 'upload_pending' THEN 1 ELSE 2 END, `+episodeOrder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []model.Task
	for rows.Next() {
		var t model.Task
		if err := rows.Scan(&t.ID, &t.Status, &t.Paused, &t.Source.FileSize, &t.Download.TotalBytes, &t.Download.CompletedBytes); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// Kept private and separate from progress writes: an upload URL or byte count is not a download validator.
func (s *FileStore) DownloadETag(ctx context.Context, id string) (string, error) {
	var tag string
	err := s.db.QueryRowContext(ctx, "SELECT dl_etag FROM tasks WHERE id=?", id).Scan(&tag)
	return tag, err
}
func (s *FileStore) SetDownloadETag(ctx context.Context, t model.Task, tag string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, "UPDATE tasks SET dl_etag=? WHERE id=? AND status='downloading' AND retry_count=?", tag, t.ID, t.RetryCount)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

type TaskFilter struct {
	ScanID        string
	Statuses, IDs []string
}

func (f TaskFilter) clause() (string, []any) {
	var cond []string
	var args []any
	if f.ScanID != "" {
		cond = append(cond, "scan_session_id=?")
		args = append(args, f.ScanID)
	}
	add := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		cond = append(cond, column+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")+")")
		for _, v := range values {
			args = append(args, v)
		}
	}
	add("status", f.Statuses)
	add("id", f.IDs)
	if len(cond) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(cond, " AND "), args
}

func (s *FileStore) TaskIDs(ctx context.Context, f TaskFilter) ([]string, error) {
	where, args := f.clause()
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM tasks"+where+" ORDER BY "+episodeOrder, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *FileStore) TaskPage(ctx context.Context, f TaskFilter, page, size int) (model.TaskListResult, error) {
	out := model.TaskListResult{Items: []model.Task{}, Page: page, PageSize: size}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	where, args := f.clause()
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks"+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	if out.Total == 0 || page-1 > (out.Total-1)/size {
		return out, nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+taskColumns+" FROM tasks"+where+" ORDER BY "+episodeOrder+" LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, t)
	}
	return out, rows.Err()
}

func (s *FileStore) TaskStats(ctx context.Context) (model.TaskStats, error) {
	var out model.TaskStats
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER(WHERE status='queued'),COUNT(*) FILTER(WHERE status IN ('downloading','uploading','saving')),COUNT(*) FILTER(WHERE status='canceled'),COUNT(*) FILTER(WHERE status='completed'),COUNT(*) FILTER(WHERE status IN ('download_failed','upload_failed')) FROM tasks`).Scan(&out.Total, &out.Queued, &out.Active, &out.Canceled, &out.Completed, &out.Failed)
	return out, err
}
