package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"emosup/backend/internal/model"
	"emosup/backend/internal/utils"
)

var ErrDuplicateBTTask = errors.New("BT 文件已有转存任务")

// The transaction holds the store writer lock, so retries/updates and new
// scans enforce the same identity rule without a check-then-write race.
func conflictingBTTask(ctx context.Context, tx *sql.Tx, task model.Task) (string, error) {
	if task.Source.BTHash == "" || task.Source.BTFileIndex == nil || task.Status == model.TaskStatusCanceled {
		return "", nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM tasks
WHERE source_bt_hash = ? COLLATE NOCASE AND source_bt_file_index = ?
  AND target_item_type = ? AND target_item_id = ? AND status <> ? AND id <> ? LIMIT 1`,
		task.Source.BTHash, *task.Source.BTFileIndex, task.Target.ItemType, task.Target.ItemID, string(model.TaskStatusCanceled), task.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

type TaskBatchCreateFailure struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
}

type TaskBatchCreateResult struct {
	Created []model.Task
	Failed  []TaskBatchCreateFailure
}

// CreateTasksForScan inserts tasks and their initial log entries in the same
// transaction as scan-item cleanup, so a partial queue can never be left behind.
func (s *FileStore) CreateTasksForScan(ctx context.Context, scanID string, tasks []model.Task) (TaskBatchCreateResult, error) {
	result := TaskBatchCreateResult{
		Created: make([]model.Task, 0, len(tasks)),
		Failed:  make([]TaskBatchCreateFailure, 0),
	}
	if len(tasks) == 0 {
		return result, nil
	}

	tx, err := s.beginWrite(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()

	var scanExists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM scans WHERE id = ?`, scanID).Scan(&scanExists); err != nil {
		return result, err
	}
	if scanExists == 0 {
		return result, os.ErrNotExist
	}

	activeByItemID := make(map[string]struct{})
	rows, err := tx.QueryContext(ctx, `
SELECT scan_item_id, status FROM tasks
WHERE scan_session_id = ? AND scan_item_id <> ''`, scanID)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var itemID, status string
		if err := rows.Scan(&itemID, &status); err != nil {
			_ = rows.Close()
			return result, err
		}
		if status == string(model.TaskStatusCompleted) || status == string(model.TaskStatusCanceled) {
			continue
		}
		activeByItemID[itemID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}

	seen := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		itemID := strings.TrimSpace(task.ScanItemID)
		if itemID == "" {
			result.Failed = append(result.Failed, TaskBatchCreateFailure{ItemID: itemID, Reason: "scan item id is empty"})
			continue
		}
		if _, ok := seen[itemID]; ok {
			result.Failed = append(result.Failed, TaskBatchCreateFailure{ItemID: itemID, Reason: "duplicate item id in request"})
			continue
		}
		if _, ok := activeByItemID[itemID]; ok {
			result.Failed = append(result.Failed, TaskBatchCreateFailure{ItemID: itemID, Reason: "active task already exists for scan item"})
			continue
		}
		existingID, err := conflictingBTTask(ctx, tx.Tx, task)
		if err != nil {
			return result, err
		}
		if existingID != "" {
			result.Failed = append(result.Failed, TaskBatchCreateFailure{ItemID: itemID, Reason: "BT 文件已有关联任务，请查看或重试: " + existingID})
			continue
		}
		// Consume the same confirmed target the caller reviewed, inside the write transaction.
		res, err := tx.ExecContext(ctx, `DELETE FROM scan_items WHERE scan_session_id=? AND id=? AND confirmed=1 AND selected_item_type=? AND selected_item_id=?`, scanID, itemID, task.Target.ItemType, task.Target.ItemID)
		if err != nil {
			return result, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return result, err
		}
		if n != 1 {
			result.Failed = append(result.Failed, TaskBatchCreateFailure{ItemID: itemID, Reason: "scan item was removed or its selection changed"})
			continue
		}
		if err := upsertTaskTx(ctx, tx.Tx, task); err != nil {
			return result, err
		}
		if err := insertLogTx(ctx, tx.Tx, task.ID, model.TaskLogItem{
			ID:      utils.NewID("log"),
			Level:   "info",
			Message: "task created from scan item",
			Time:    time.Now(),
		}); err != nil {
			return result, err
		}

		seen[itemID] = struct{}{}
		activeByItemID[itemID] = struct{}{}
		result.Created = append(result.Created, task)
	}

	if len(result.Created) > 0 {
		if err := refreshScanCountsTx(ctx, tx.Tx, scanID); err != nil {
			return result, err
		}
		var remaining int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM scan_items WHERE scan_session_id = ?`, scanID).Scan(&remaining); err != nil {
			return result, err
		}
		if remaining == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM scans WHERE id = ?`, scanID); err != nil {
				return result, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// CreateManualTasks inserts manually created tasks and their initial log entries directly into the database.
func (s *FileStore) CreateManualTasks(ctx context.Context, tasks []model.Task) (TaskBatchCreateResult, error) {
	result := TaskBatchCreateResult{
		Created: make([]model.Task, 0, len(tasks)),
		Failed:  make([]TaskBatchCreateFailure, 0),
	}
	if len(tasks) == 0 {
		return result, nil
	}

	tx, err := s.beginWrite(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, task := range tasks {
		if err := upsertTaskTx(ctx, tx.Tx, task); err != nil {
			return result, err
		}
		if err := insertLogTx(ctx, tx.Tx, task.ID, model.TaskLogItem{
			ID:      utils.NewID("log"),
			Level:   "info",
			Message: "manual task created",
			Time:    time.Now(),
		}); err != nil {
			return result, err
		}
		result.Created = append(result.Created, task)
	}

	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}
