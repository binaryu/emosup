package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
	"emosup/backend/internal/store"
	"emosup/backend/internal/utils"
)

type TaskService struct {
	store          *store.FileStore
	openListClient client.OpenListClient

	runMu     sync.Mutex
	runCancel map[string]*taskRunHandle
}

type taskRunHandle struct {
	cancel context.CancelFunc
}

type TaskServiceError struct {
	Code    int
	Message string
}

func (e *TaskServiceError) Error() string {
	return e.Message
}

type BatchCreateTasksRequest struct {
	ScanSessionID string   `json:"scan_session_id"`
	ItemIDs       []string `json:"item_ids"`
	// KeepLocalFile keeps the local file after a successful upload (BT/PT
	// seeding, or local retention). nil = false.
	KeepLocalFile *bool `json:"keep_local_file"`
}

type BatchCreateTasksResult struct {
	Created []CreatedTaskItem `json:"created"`
	Failed  []FailedTaskItem  `json:"failed"`
}

type CreatedTaskItem struct {
	TaskID string `json:"task_id"`
	ItemID string `json:"item_id"`
}

type FailedTaskItem struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
}

type CreateManualTaskItem struct {
	Path      string `json:"path"`
	FileName  string `json:"file_name"`
	FileSize  int64  `json:"file_size"`
	ItemType  string `json:"item_type"` // "ve" or "vl"
	ItemID    int64  `json:"item_id"`
	ItemTitle string `json:"item_title"`
}

type CreateManualTasksRequest struct {
	Source        string                 `json:"source"` // "openlist" or "local"
	Items         []CreateManualTaskItem `json:"items"`
	KeepLocalFile *bool                  `json:"keep_local_file"`
}

type CreateManualTasksResult struct {
	Created []model.Task     `json:"created"`
	Failed  []FailedTaskItem `json:"failed"`
}

type ListTasksRequest struct {
	Status   string
	Page     int
	PageSize int
	ScanID   string
	IDs      string
}

func NewTaskService(store *store.FileStore, openListClients ...client.OpenListClient) *TaskService {
	var openListClient client.OpenListClient
	if len(openListClients) > 0 {
		openListClient = openListClients[0]
	}

	return &TaskService{
		store:          store,
		openListClient: openListClient,
	}
}

func (s *TaskService) RegisterTaskRun(taskID string, cancel context.CancelFunc) func() {
	handle := &taskRunHandle{cancel: cancel}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.runCancel == nil {
		s.runCancel = make(map[string]*taskRunHandle)
	}
	s.runCancel[taskID] = handle
	return func() {
		s.runMu.Lock()
		defer s.runMu.Unlock()
		if current := s.runCancel[taskID]; current == handle {
			delete(s.runCancel, taskID)
		}
	}
}

func (s *TaskService) cancelTaskRun(taskID string) {
	s.runMu.Lock()
	handle := s.runCancel[taskID]
	s.runMu.Unlock()
	if handle != nil {
		handle.cancel()
	}
}

func (s *TaskService) BatchCreateTasks(ctx context.Context, req BatchCreateTasksRequest) (result BatchCreateTasksResult, err error) {
	started := time.Now()
	log.Printf("batch-create started: scan=%s items=%d", req.ScanSessionID, len(req.ItemIDs))
	defer func() {
		log.Printf("batch-create finished: scan=%s created=%d failed=%d elapsed=%s",
			req.ScanSessionID, len(result.Created), len(result.Failed), time.Since(started))
		if err != nil {
			log.Printf("batch-create error: scan=%s err=%v", req.ScanSessionID, err)
		}
	}()

	if strings.TrimSpace(req.ScanSessionID) == "" {
		return result, newTaskServiceError(http.StatusBadRequest, "scan_session_id is required")
	}
	if len(req.ItemIDs) == 0 {
		return result, newTaskServiceError(http.StatusBadRequest, "item_ids is required")
	}

	scan, err := s.store.GetScan(req.ScanSessionID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, newTaskServiceError(http.StatusNotFound, "scan session not found")
		}
		return result, err
	}

	cfg, err := s.store.LoadConfig()
	if err != nil {
		return result, err
	}

	result = BatchCreateTasksResult{
		Created: make([]CreatedTaskItem, 0, len(req.ItemIDs)),
		Failed:  make([]FailedTaskItem, 0),
	}
	seen := make(map[string]struct{}, len(req.ItemIDs))
	tasksToCreate := make([]model.Task, 0, len(req.ItemIDs))

	keepLocalFile := false
	if req.KeepLocalFile != nil {
		keepLocalFile = *req.KeepLocalFile
	}

	for _, rawItemID := range req.ItemIDs {
		itemID := strings.TrimSpace(rawItemID)
		if itemID == "" {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: rawItemID, Reason: "item id is empty"})
			continue
		}
		if _, ok := seen[itemID]; ok {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: itemID, Reason: "duplicate item id in request"})
			continue
		}
		seen[itemID] = struct{}{}

		scanItem, found := findScanItem(scan, itemID)
		if !found {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: itemID, Reason: "scan item not found"})
			continue
		}
		if reason := validateScanItemForTask(scan, scanItem); reason != "" {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: itemID, Reason: reason})
			continue
		}
		task := newTaskFromScan(scan, scanItem, cfg.Emos.Storage, ResolveLocalMediaRoot(cfg.Local.Root, cfg.Download.Dir, s.store.Root()), cfg.Download.Dir, keepLocalFile)
		if task.Source.BTHash != "" {
			realPath, pathErr := filepath.EvalSymlinks(task.Download.LocalPath)
			info, statErr := os.Stat(task.Download.LocalPath)
			if pathErr != nil || statErr != nil || !filepath.IsAbs(task.Download.LocalPath) || realPath != task.Download.LocalPath || !info.Mode().IsRegular() || info.Size() != task.Source.FileSize {
				result.Failed = append(result.Failed, FailedTaskItem{ItemID: itemID, Reason: "BT 文件已移动、发生变化或不可访问，请重新扫描"})
				continue
			}
		} else if isDiskSource(task.Source.Type) {
			file, err := NewLocalService(s.store).verifiedFile(scanItem.OpenListPath, task.Source.FileSize)
			if err != nil {
				result.Failed = append(result.Failed, FailedTaskItem{ItemID: itemID, Reason: err.Error()})
				continue
			}
			task.Download.LocalPath = file.Path
			task.Download.TotalBytes, task.Download.CompletedBytes, task.Source.FileSize, task.Upload.TotalBytes = file.Size, file.Size, file.Size, file.Size
		}
		tasksToCreate = append(tasksToCreate, task)
	}

	if len(tasksToCreate) > 0 {
		stored, storeErr := s.store.CreateTasksForScan(ctx, scan.ID, tasksToCreate)
		if storeErr != nil {
			if errors.Is(storeErr, os.ErrNotExist) {
				return result, newTaskServiceError(http.StatusNotFound, "scan session not found")
			}
			return result, storeErr
		}
		for _, task := range stored.Created {
			result.Created = append(result.Created, CreatedTaskItem{TaskID: task.ID, ItemID: task.ScanItemID})
		}
		for _, failure := range stored.Failed {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: failure.ItemID, Reason: failure.Reason})
		}
	}

	return result, nil
}

func (s *TaskService) CreateManualTasks(ctx context.Context, req CreateManualTasksRequest) (CreateManualTasksResult, error) {
	if len(req.Items) == 0 {
		return CreateManualTasksResult{}, newTaskServiceError(http.StatusBadRequest, "items is required")
	}

	cfg, err := s.store.LoadConfig()
	if err != nil {
		return CreateManualTasksResult{}, err
	}

	keepLocalFile := false
	if req.KeepLocalFile != nil {
		keepLocalFile = *req.KeepLocalFile
	}

	if strings.EqualFold(req.Source, "bt") {
		keepLocalFile = true
	}
	isLocal := isDiskSource(req.Source)
	storage := cfg.Emos.Storage
	if strings.TrimSpace(storage) == "" {
		storage = "default"
	}

	var openListAccess client.OpenListAccess
	if !isLocal && s.openListClient != nil {
		openListAccess = client.OpenListAccess{
			BaseURL:  strings.TrimSpace(cfg.OpenList.BaseURL),
			Username: strings.TrimSpace(cfg.OpenList.Username),
			Password: strings.TrimSpace(cfg.OpenList.Password),
			Token:    strings.TrimSpace(cfg.OpenList.Token),
		}
		if openListAccess.Token == "" && openListAccess.Username != "" && openListAccess.Password != "" {
			if token, authErr := s.openListClient.Login(ctx, openListAccess); authErr == nil {
				openListAccess.Token = token
			}
		}
	}

	now := time.Now()
	tasksToCreate := make([]model.Task, 0, len(req.Items))
	result := CreateManualTasksResult{
		Created: make([]model.Task, 0, len(req.Items)),
		Failed:  make([]FailedTaskItem, 0),
	}

	for _, item := range req.Items {
		itemPath := strings.TrimSpace(item.Path)
		if itemPath == "" {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: item.FileName, Reason: "path is required"})
			continue
		}
		fileName := strings.TrimSpace(item.FileName)
		if fileName == "" {
			fileName = filepath.Base(itemPath)
		}
		if fileName == "." || fileName == ".." || strings.ContainsAny(fileName, "/\\\x00") {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: fileName, Reason: "invalid file name"})
			continue
		}
		itemType := strings.ToLower(strings.TrimSpace(item.ItemType))
		if itemType != "ve" && itemType != "vl" {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: fileName, Reason: "item_type must be 've' or 'vl'"})
			continue
		}
		if item.ItemID <= 0 {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: fileName, Reason: "item_id must be greater than 0"})
			continue
		}

		rawURL := ""
		fileSize := max(int64(0), item.FileSize)
		var completedBytes int64
		if !isLocal {
			if s.openListClient != nil && openListAccess.BaseURL != "" {
				if rLink, rErr := s.openListClient.GetRawLink(ctx, openListAccess, itemPath); rErr == nil {
					rawURL = rLink
				}
			}
		}

		parsed := utils.ParseEpisodeInfo(fileName, itemPath)
		title := strings.TrimSpace(item.ItemTitle)
		if title == "" {
			title = fileName
		}

		sourceType := "openlist"
		status := model.TaskStatusQueued
		localPath := ""
		downloadStatus := ""
		downloadProgress := float64(0)
		uploadStatus := "pending"

		if isLocal {
			if strings.EqualFold(req.Source, "bt") {
				sourceType = "bt"
			} else {
				sourceType = "local"
			}
			status = model.TaskStatusUploadPending
			file, err := NewLocalService(s.store).verifiedFile(itemPath, fileSize)
			if err != nil {
				result.Failed = append(result.Failed, FailedTaskItem{ItemID: fileName, Reason: err.Error()})
				continue
			}
			localPath, fileSize, completedBytes = file.Path, file.Size, file.Size
			downloadStatus, downloadProgress = "complete", 100
		}

		task := model.Task{
			ID:            utils.NewID("task"),
			ScanSessionID: "",
			ScanItemID:    "",
			Status:        status,
			KeepLocalFile: keepLocalFile,
			RetryCount:    0,
			Source: model.TaskSource{
				Type:     sourceType,
				Path:     itemPath,
				RawURL:   rawURL,
				FileName: fileName,
				FileSize: fileSize,
			},
			Parsed: model.TaskParsed{
				Season:    parsed.Season,
				Episode:   parsed.Episode,
				IsSpecial: parsed.IsSpecial,
			},
			Target: model.TaskTarget{
				TMDBID:   0,
				ItemType: itemType,
				ItemID:   item.ItemID,
				Title:    title,
			},
			Download: model.TaskDownload{
				TotalBytes:     fileSize,
				CompletedBytes: completedBytes,
				LocalPath:      localPath,
				Status:         downloadStatus,
				Progress:       downloadProgress,
			},
			Upload: model.TaskUpload{
				Storage:    storage,
				TotalBytes: fileSize,
				Status:     uploadStatus,
			},
			Result:    model.TaskResult{},
			CreatedAt: now,
			UpdatedAt: now,
		}

		tasksToCreate = append(tasksToCreate, task)
	}

	if len(tasksToCreate) > 0 {
		batchRes, storeErr := s.store.CreateManualTasks(ctx, tasksToCreate)
		if storeErr != nil {
			return result, storeErr
		}
		result.Created = append(result.Created, batchRes.Created...)
		for _, f := range batchRes.Failed {
			result.Failed = append(result.Failed, FailedTaskItem{ItemID: f.ItemID, Reason: f.Reason})
		}
	}

	return result, nil
}

func taskFilterIDs(req ListTasksRequest) (map[string]struct{}, error) {
	ids := make(map[string]struct{})
	if len(req.ScanID) > 128 || len(req.IDs) > 6000 {
		return nil, newTaskServiceError(http.StatusBadRequest, "task batch filter is too long")
	}
	if req.IDs == "" {
		return ids, nil
	}
	parts := strings.Split(req.IDs, ",")
	if len(parts) > 100 {
		return nil, newTaskServiceError(http.StatusBadRequest, "task batch filter supports at most 100 ids")
	}
	for _, id := range parts {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 128 {
			return nil, newTaskServiceError(http.StatusBadRequest, "invalid task id filter")
		}
		ids[id] = struct{}{}
	}
	return ids, nil
}

func newTaskFilter(req ListTasksRequest) (store.TaskFilter, error) {
	ids, err := taskFilterIDs(req)
	if err != nil {
		return store.TaskFilter{}, err
	}
	if len(req.Status) > 512 {
		return store.TaskFilter{}, newTaskServiceError(http.StatusBadRequest, "status filter is too long")
	}
	f := store.TaskFilter{ScanID: req.ScanID}
	for id := range ids {
		f.IDs = append(f.IDs, id)
	}
	if req.Status != "" {
		for _, status := range strings.Split(req.Status, ",") {
			f.Statuses = append(f.Statuses, strings.TrimSpace(status))
		}
	}
	return f, nil
}
func (s *TaskService) ListAllTaskIDs(ctx context.Context, req ListTasksRequest) ([]string, error) {
	f, err := newTaskFilter(req)
	if err != nil {
		return nil, err
	}
	return s.store.TaskIDs(ctx, f)
}
func (s *TaskService) ListTasks(ctx context.Context, req ListTasksRequest) (model.TaskListResult, error) {
	f, err := newTaskFilter(req)
	if err != nil {
		return model.TaskListResult{}, err
	}
	size := req.PageSize
	if size <= 0 {
		size = 20
	}
	return s.store.TaskPage(ctx, f, max(1, req.Page), min(100, size))
}

func (s *TaskService) SchedulingTasks(ctx context.Context) ([]model.Task, error) {
	return s.store.SchedulingTasks(ctx)
}

func (s *TaskService) ListAllTasks(_ context.Context) ([]model.Task, error) {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return nil, err
	}
	// Sort by season/episode so the scheduler picks in a fixed order; id
	// breaks ties so repeated calls return the same sequence.
	sort.Slice(tasks, func(i, j int) bool {
		si := taskSeason(tasks[i])
		sj := taskSeason(tasks[j])
		if si != sj {
			return si < sj
		}
		ei := taskEpisode(tasks[i])
		ej := taskEpisode(tasks[j])
		if ei != ej {
			return ei < ej
		}
		if tasks[i].Source.FileName != tasks[j].Source.FileName {
			return tasks[i].Source.FileName < tasks[j].Source.FileName
		}
		return tasks[i].ID < tasks[j].ID
	})
	return tasks, nil
}

func (s *TaskService) GetNextQueuedTask(ctx context.Context) (model.Task, bool, error) {
	tasks, err := s.ListAllTasks(ctx)
	if err != nil {
		return model.Task{}, false, err
	}

	for _, task := range tasks {
		if task.Status == model.TaskStatusQueued {
			return task, true, nil
		}
	}

	return model.Task{}, false, nil
}

// GetNextUploadTask returns the next uploadable task (saving retries first,
// then parked completed downloads). Uploads are scheduled from their own pool
// so completed files are uploaded promptly instead of piling up on disk.
func (s *TaskService) GetNextUploadTask(ctx context.Context, excludeIDs map[string]struct{}) (model.Task, bool, error) {
	tasks, err := s.ListAllTasks(ctx)
	if err != nil {
		return model.Task{}, false, err
	}
	for _, status := range []model.TaskStatus{model.TaskStatusSaving, model.TaskStatusUploadPending} {
		for _, task := range tasks {
			if task.Status != status {
				continue
			}
			if _, excluded := excludeIDs[task.ID]; excluded {
				continue
			}
			if task.Paused {
				continue
			}
			return task, true, nil
		}
	}
	return model.Task{}, false, nil
}

// GetNextDownloadTask returns the next queued download. Downloads are capped
// by the scheduler at the user-configured max concurrency and gated by free
// disk space (real task sizes), so no additional guards are needed here.
func (s *TaskService) GetNextDownloadTask(ctx context.Context, excludeIDs map[string]struct{}) (model.Task, bool, error) {
	tasks, err := s.ListAllTasks(ctx)
	if err != nil {
		return model.Task{}, false, err
	}
	for _, task := range tasks {
		if task.Status != model.TaskStatusQueued {
			continue
		}
		if _, excluded := excludeIDs[task.ID]; excluded {
			continue
		}
		if task.Paused {
			continue
		}
		return task, true, nil
	}
	return model.Task{}, false, nil
}

func (s *TaskService) BatchPauseTasks(ctx context.Context, ids []string) (paused, failed []string) {
	for _, id := range ids {
		if _, err := s.PauseTask(ctx, strings.TrimSpace(id)); err != nil {
			failed = append(failed, id)
		} else {
			paused = append(paused, id)
		}
	}
	return
}

func (s *TaskService) BatchResumeTasks(ctx context.Context, ids []string) (resumed, failed []string) {
	for _, id := range ids {
		if _, err := s.ResumeTask(ctx, strings.TrimSpace(id)); err != nil {
			failed = append(failed, id)
		} else {
			resumed = append(resumed, id)
		}
	}
	return
}

// PauseTask stops subsequent scheduling without interrupting the current execution.
func (s *TaskService) PauseTask(ctx context.Context, id string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(id, func(task *model.Task) error {
		switch task.Status {
		case model.TaskStatusQueued, model.TaskStatusDownloading, model.TaskStatusDownloadCompleted,
			model.TaskStatusUploadPending, model.TaskStatusUploading, model.TaskStatusSaving:
		default:
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot pause scheduling", task.Status))
		}
		task.Paused = true
		task.UpdatedAt = now
		return nil
	})
	if err == nil {
		_ = s.appendTaskLog(id, "info", "task scheduling paused; current execution will continue")
	}
	return task, err
}

func (s *TaskService) ResumeTask(ctx context.Context, id string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(id, func(task *model.Task) error {
		task.Paused = false
		task.UpdatedAt = now
		return nil
	})
	if err == nil {
		_ = s.appendTaskLog(id, "info", "task scheduling resumed")
	}
	return task, err
}

func (s *TaskService) BatchDeleteTasks(ctx context.Context, ids []string) (deleted []string, failed []string) {
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if err := s.DeleteTask(ctx, id); err != nil {
			failed = append(failed, id)
		} else {
			deleted = append(deleted, id)
		}
	}
	return deleted, failed
}

func (s *TaskService) DeleteTask(ctx context.Context, id string) error {
	task, err := s.GetTask(ctx, id)
	if err != nil {
		return err
	}

	// Don't allow deleting active tasks (safety)
	if task.Status == model.TaskStatusDownloading || task.Status == model.TaskStatusUploading || task.Status == model.TaskStatusSaving {
		return newTaskServiceError(http.StatusBadRequest, "cannot delete an active task, cancel it first")
	}

	removed, err := s.store.DeleteTaskIfUnchanged(ctx, task)
	if err != nil {
		return err
	}
	if !removed {
		return newTaskServiceError(http.StatusConflict, "task changed before deletion; refresh and try again")
	}
	s.removeTaskDownloadedFiles(task)
	return nil
}

func (s *TaskService) removeTaskDownloadedFiles(task model.Task) {
	if s.shouldKeepTaskFile(task) {
		return
	}

	localPath := toContainerPath(strings.TrimSpace(task.Download.LocalPath))
	if localPath == "" {
		return
	}

	// Remove main file
	if err := os.Remove(localPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[delete] remove downloaded file failed: task=%s path=%s err=%v", task.ID, localPath, err)
	} else if err == nil {
		log.Printf("[delete] removed downloaded file: task=%s path=%s", task.ID, localPath)
	}

	if isDiskSource(task.Source.Type) {
		return
	} // .partmulti is never ours beside an original media file.
	// Remove any multi-thread temp file
	partPath := localPath + ".partmulti"
	if err := os.Remove(partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[delete] remove temp file failed: task=%s path=%s err=%v", task.ID, partPath, err)
	} else if err == nil {
		log.Printf("[delete] removed temp file: task=%s path=%s", task.ID, partPath)
	}
}

func (s *TaskService) LoadConfig(_ context.Context) (model.AppConfig, error) {
	return s.store.LoadConfig()
}

func (s *TaskService) GetTask(_ context.Context, id string) (model.Task, error) {
	task, err := s.store.GetTask(strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return model.Task{}, newTaskServiceError(http.StatusNotFound, "task not found")
		}
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) GetTaskLog(ctx context.Context, id string) (model.TaskLog, error) {
	task, err := s.GetTask(ctx, id)
	if err != nil {
		return model.TaskLog{}, err
	}

	taskLog, err := s.store.GetTaskLog(task.ID)
	if err != nil {
		return model.TaskLog{}, err
	}
	return taskLog, nil
}

func (s *TaskService) GetTaskStats(ctx context.Context) (model.TaskStats, error) {
	return s.store.TaskStats(ctx)
}

func (s *TaskService) PrepareTaskDownload(ctx context.Context, taskID string) (model.Task, error) {
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return model.Task{}, err
	}

	downloadDir := strings.TrimSpace(cfg.Download.Dir)
	if downloadDir == "" {
		return model.Task{}, newTaskServiceError(http.StatusInternalServerError, "download dir is required")
	}
	if err := utils.EnsureDir(downloadDir); err != nil {
		return model.Task{}, fmt.Errorf("create download dir: %w", err)
	}

	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Paused {
			return newTaskServiceError(http.StatusConflict, "task scheduling is paused; cannot start download")
		}
		if task.Status != model.TaskStatusQueued {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot start download", task.Status))
		}

		fileName := buildDownloadFileName(*task)
		task.Status = model.TaskStatusDownloading
		task.UpdatedAt = now
		task.FinishedAt = nil
		clearTaskError(task)
		task.Download.SaveDir = downloadDir
		task.Download.LocalPath = filepath.Join(toContainerPath(downloadDir), fileName)
		task.Download.Status = "starting"
		task.Download.TotalBytes = task.Source.FileSize
		task.Download.CompletedBytes = 0
		task.Download.Progress = 0
		task.Download.Speed = 0
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}

	if err := s.appendTaskLog(task.ID, "info", "task download started"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) SyncDownloadStatus(ctx context.Context, taskID string, dlStatus client.DownloadStatus) (model.Task, error) {
	now := time.Now()
	return s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		task.UpdatedAt = now
		task.Download.Status = dlStatus.Status
		if task.Status != model.TaskStatusDownloading {
			return newTaskServiceError(http.StatusConflict, "task is no longer downloading")
		}
		if dlStatus.TotalLength < 0 || dlStatus.CompletedLength < 0 ||
			(dlStatus.TotalLength > 0 && dlStatus.CompletedLength > dlStatus.TotalLength) {
			return newTaskServiceError(http.StatusBadRequest, "invalid download byte counts")
		}
		// The executor reports the HTTP total, or 0 when unknown. Neither
		// stale scan metadata nor an old retry's counters can override it.
		task.Download.TotalBytes = dlStatus.TotalLength
		task.Download.CompletedBytes = dlStatus.CompletedLength
		task.Download.Progress = calculateProgress(task.Download.CompletedBytes, task.Download.TotalBytes)
		task.Download.Speed = dlStatus.DownloadSpeed
		if localPath := firstDownloadFilePath(dlStatus); localPath != "" {
			task.Download.LocalPath = localPath
		}
		if task.Download.Status == "complete" {
			task.Download.Progress = 100
		}
		return nil
	})
}

func (s *TaskService) MarkDownloadFailed(ctx context.Context, taskID, message string) (model.Task, error) {
	return s.MarkDownloadFailedWithDetails(ctx, taskID, "download", "download_failed", message)
}

func (s *TaskService) MarkDownloadFailedWithDetails(ctx context.Context, taskID, stage, code, message string) (model.Task, error) {
	now := time.Now()
	trimmedMessage := strings.TrimSpace(message)
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if task.Status != model.TaskStatusDownloading && task.Status != model.TaskStatusDownloadCompleted && task.Status != model.TaskStatusQueued {
			return newTaskServiceError(http.StatusConflict, "task phase has changed")
		}
		task.Status = model.TaskStatusDownloadFailed
		applyTaskError(task, now, stage, code, trimmedMessage)
		task.Download.Status = "error"
		task.Download.Speed = 0
		task.UpdatedAt = now
		task.FinishedAt = &now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "error", "download failed: "+trimmedMessage); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) MarkDownloadCompleted(ctx context.Context, taskID string, dlStatus client.DownloadStatus) (model.Task, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return model.Task{}, err
	}
	if task.Status != model.TaskStatusDownloading {
		return model.Task{}, newTaskServiceError(http.StatusConflict, "task is no longer downloading")
	}
	localPath := toContainerPath(firstNonEmptyTaskString(firstDownloadFilePath(dlStatus), task.Download.LocalPath))
	info, err := os.Stat(localPath)
	if err == nil && (!info.Mode().IsRegular() || info.Size() <= 0) {
		err = errors.New("downloaded file is not a non-empty regular file")
	}
	if err == nil && (dlStatus.TotalLength != info.Size() || dlStatus.CompletedLength != info.Size()) {
		err = fmt.Errorf("download size mismatch: file=%d total=%d completed=%d", info.Size(), dlStatus.TotalLength, dlStatus.CompletedLength)
	}
	if err != nil {
		failed, markErr := s.MarkDownloadFailedWithDetails(ctx, taskID, "download", "download_file_invalid", err.Error())
		return failed, firstNonNil(markErr, err)
	}

	// Publish completion only after validation; persisted totals are actual
	// file bytes, not the maximum of estimates or previous retry counters.
	now := time.Now()
	task, err = s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusDownloading {
			return newTaskServiceError(http.StatusConflict, "task is no longer downloading")
		}
		task.Download.Status = "complete"
		task.Download.LocalPath = localPath
		task.Download.TotalBytes = info.Size()
		task.Download.CompletedBytes = info.Size()
		task.Download.Progress = 100
		task.Download.Speed = 0
		task.Status = model.TaskStatusDownloadCompleted
		task.UpdatedAt = now
		clearTaskError(task)
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "download completed"); err != nil {
		return model.Task{}, err
	}
	return s.MoveTaskToUploadPending(ctx, taskID)
}

func (s *TaskService) MoveTaskToUploadPending(_ context.Context, taskID string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusDownloadCompleted && task.Status != model.TaskStatusUploadPending {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot move to upload_pending", task.Status))
		}
		task.Status = model.TaskStatusUploadPending
		task.Download.Status = "complete"
		task.Download.Progress = 100
		task.Download.Speed = 0
		task.Upload.Status = "pending"
		task.Upload.Speed = 0
		task.Upload.TotalBytes = task.Download.TotalBytes
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "task moved to upload_pending"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) PrepareTaskUpload(_ context.Context, taskID string, totalBytes int64) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Paused {
			return newTaskServiceError(http.StatusConflict, "task scheduling is paused; cannot start upload")
		}
		if task.Status != model.TaskStatusUploadPending {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot start upload", task.Status))
		}
		if strings.TrimSpace(task.Download.LocalPath) == "" {
			return newTaskServiceError(http.StatusBadRequest, "task download.local_path is required for upload")
		}

		task.Status = model.TaskStatusUploading
		clearTaskError(task)
		task.UpdatedAt = now
		task.FinishedAt = nil
		task.Upload.Status = "uploading"
		task.Upload.MediaID = ""
		task.Upload.Speed = 0
		task.Upload.SaveRetryCount = 0
		task.Upload.LastSaveError = ""
		if !hasResumableUploadContext(*task) {
			task.Upload.FileID = ""
			task.Upload.UploadURL = ""
			task.Upload.SourceModTimeNS = 0
			task.Upload.UploadedBytes = 0
			task.Upload.Progress = 0
			task.Upload.UploadType = ""
			task.Upload.MultipartSizeMin = 0
			task.Upload.MultipartSizeMax = 0
			task.Upload.MultipartPresigns = nil
			task.Upload.MultipartParts = nil
		}
		task.Upload.TotalBytes = totalBytes
		task.Upload.Progress = calculateProgress(task.Upload.UploadedBytes, totalBytes)
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "upload started"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) SetUploadContext(_ context.Context, taskID string, result client.EmosUploadTokenResult, sourceModTimeNS int64) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusUploading {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot attach upload context", task.Status))
		}
		task.Upload.Storage = firstNonEmptyTaskString(result.Storage, task.Upload.Storage, "default")
		task.Upload.FileID = strings.TrimSpace(result.FileID)
		task.Upload.UploadURL = strings.TrimSpace(result.UploadURL)
		task.Upload.SourceModTimeNS = sourceModTimeNS
		task.Upload.UploadType = firstNonEmptyTaskString(result.UploadType, task.Upload.UploadType, "onedrive")
		task.Upload.MultipartSizeMin = result.MultipartSizeMin
		task.Upload.MultipartSizeMax = result.MultipartSizeMax
		task.Upload.MultipartPresigns = nil
		task.Upload.MultipartParts = nil
		task.Upload.UploadedBytes = 0
		task.Upload.Progress = 0
		task.Upload.MediaID = ""
		task.Upload.Status = "uploading"
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "upload token acquired"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) SetMultipartPresigns(_ context.Context, taskID string, chunkSize int64, presigns []model.UploadMultipartPart) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusUploading {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot attach multipart presigns", task.Status))
		}
		if task.Upload.UploadType == "" {
			task.Upload.UploadType = "multipart"
		}
		// Once URLs are issued, these byte boundaries belong to the upload session.
		task.Upload.MultipartSizeMin = chunkSize
		task.Upload.MultipartSizeMax = chunkSize
		task.Upload.MultipartPresigns = presigns
		task.Upload.Status = "uploading"
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", fmt.Sprintf("multipart presigns acquired: %d parts", len(presigns))); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) RecordMultipartPart(ctx context.Context, taskID string, retryCount int, part model.UploadMultipartPart, progress client.EmosUploadProgress) (model.Task, error) {
	now := time.Now()
	return s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if part.Number <= 0 || strings.TrimSpace(part.ETag) == "" {
			return newTaskServiceError(http.StatusBadRequest, "multipart acknowledgement requires a part number and ETag")
		}
		if progress.TotalBytes <= 0 || progress.UploadedBytes < 0 || progress.UploadedBytes > progress.TotalBytes || progress.Speed < 0 {
			return newTaskServiceError(http.StatusBadRequest, "invalid upload progress")
		}
		if task.Status != model.TaskStatusUploading {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot record multipart part", task.Status))
		}
		if task.RetryCount != retryCount {
			return newTaskServiceError(http.StatusConflict, fmt.Sprintf("task retry count %d cannot record multipart part from attempt %d", task.RetryCount, retryCount))
		}
		parts := make([]model.UploadMultipartPart, 0, len(task.Upload.MultipartParts)+1)
		replaced := false
		for _, existing := range task.Upload.MultipartParts {
			if existing.Number == part.Number {
				parts = append(parts, part)
				replaced = true
				continue
			}
			parts = append(parts, existing)
		}
		if !replaced {
			parts = append(parts, part)
		}
		task.Upload.MultipartParts = parts
		task.Upload.Status = "uploading"
		task.Upload.TotalBytes = progress.TotalBytes
		task.Upload.UploadedBytes = maxInt64(task.Upload.UploadedBytes, progress.UploadedBytes)
		task.Upload.Progress = calculateProgress(task.Upload.UploadedBytes, task.Upload.TotalBytes)
		task.Upload.Speed = progress.Speed
		task.UpdatedAt = now
		return nil
	})
}

func (s *TaskService) SyncUploadProgress(ctx context.Context, taskID string, retryCount int, progress client.EmosUploadProgress) (model.Task, error) {
	now := time.Now()
	return s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if task.Status != model.TaskStatusUploading || task.RetryCount != retryCount {
			return newTaskServiceError(http.StatusConflict, "upload attempt is no longer active")
		}
		if progress.TotalBytes <= 0 || progress.UploadedBytes < 0 || progress.UploadedBytes > progress.TotalBytes || progress.Speed < 0 {
			return newTaskServiceError(http.StatusBadRequest, "invalid upload progress")
		}
		task.UpdatedAt = now
		task.Upload.Status = "uploading"
		task.Upload.TotalBytes = progress.TotalBytes
		task.Upload.UploadedBytes = progress.UploadedBytes
		task.Upload.Progress = calculateProgress(task.Upload.UploadedBytes, task.Upload.TotalBytes)
		task.Upload.Speed = progress.Speed
		if task.Upload.UploadedBytes >= task.Upload.TotalBytes && task.Upload.TotalBytes > 0 {
			task.Upload.Progress = 100
		}
		return nil
	})
}

func (s *TaskService) MarkUploadSaving(_ context.Context, taskID string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusUploading && task.Status != model.TaskStatusSaving {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot enter saving", task.Status))
		}
		task.Status = model.TaskStatusSaving
		task.Upload.Status = "saving"
		task.Upload.Progress = 100
		task.Upload.UploadedBytes = maxInt64(task.Upload.TotalBytes, task.Upload.UploadedBytes)
		task.Upload.Speed = 0
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "upload finished, waiting save"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) RecordSaveRetry(_ context.Context, taskID, message string) (model.Task, error) {
	now := time.Now()
	trimmedMessage := strings.TrimSpace(message)
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if task.Status != model.TaskStatusSaving {
			return newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot record save retry", task.Status))
		}
		task.Upload.Status = "saving"
		task.Upload.SaveRetryCount++
		task.Upload.LastSaveError = trimmedMessage
		task.Upload.Speed = 0
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "warn", "save retrying: "+trimmedMessage); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) MarkUploadCompleted(ctx context.Context, taskID, mediaID string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if task.Status != model.TaskStatusSaving {
			return newTaskServiceError(http.StatusConflict, "task phase has changed")
		}
		task.Status = model.TaskStatusCompleted
		clearTaskError(task)
		task.UpdatedAt = now
		task.FinishedAt = &now
		task.Upload.Status = "completed"
		task.Upload.MediaID = strings.TrimSpace(mediaID)
		task.Upload.Progress = 100
		task.Upload.UploadedBytes = maxInt64(task.Upload.TotalBytes, task.Upload.UploadedBytes)
		task.Upload.Speed = 0
		task.Upload.LastSaveError = ""
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "save completed"); err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "task completed"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) MarkUploadFailed(ctx context.Context, taskID, message string) (model.Task, error) {
	return s.MarkUploadFailedWithDetails(ctx, taskID, "upload", "upload_failed", message)
}

func (s *TaskService) MarkUploadFailedWithDetails(ctx context.Context, taskID, stage, code, message string) (model.Task, error) {
	now := time.Now()
	trimmedMessage := strings.TrimSpace(message)
	task, err := s.store.UpdateTask(taskID, func(task *model.Task) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if task.Status != model.TaskStatusUploading && task.Status != model.TaskStatusUploadPending && task.Status != model.TaskStatusSaving {
			return newTaskServiceError(http.StatusConflict, "task phase has changed")
		}
		task.Status = model.TaskStatusUploadFailed
		applyTaskError(task, now, stage, code, trimmedMessage)
		task.UpdatedAt = now
		task.FinishedAt = &now
		task.Upload.Status = "failed"
		task.Upload.Speed = 0
		if trimmedMessage != "" {
			task.Upload.LastSaveError = trimmedMessage
		}
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "error", "upload failed: "+trimmedMessage); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) RecoverSavingTask(ctx context.Context, taskID string) (model.Task, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return model.Task{}, err
	}

	if strings.TrimSpace(task.Upload.FileID) == "" || strings.TrimSpace(task.Target.ItemType) == "" || task.Target.ItemID <= 0 {
		return s.MarkUploadFailedWithDetails(ctx, taskID, "recovery", "recovery_context_missing", "save context missing during recovery")
	}

	now := time.Now()
	task, err = s.store.UpdateTask(taskID, func(task *model.Task) error {
		task.Status = model.TaskStatusSaving
		task.Upload.Status = "saving"
		task.Upload.Speed = 0
		task.UpdatedAt = now
		task.FinishedAt = nil
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", "saving task recovered for save retry"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) RecoverInterruptedUpload(ctx context.Context, taskID string) (model.Task, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return model.Task{}, err
	}
	if ok, _ := hasReusableLocalFile(task); !ok {
		return s.MarkUploadFailedWithDetails(ctx, taskID, "recovery", "local_file_missing", "local file missing after interrupted upload")
	}
	// Preserve resumable upload context (FileID, UploadURL, multipart presigns/parts) for retry
	// Set status to upload_pending so the scheduler will retry with resume
	now := time.Now()
	task, err = s.store.UpdateTask(taskID, func(task *model.Task) error {
		task.Status = model.TaskStatusUploadPending
		task.Upload.MediaID = ""
		task.Upload.Progress = 0
		task.Upload.Speed = 0
		task.Upload.Status = "pending"
		task.Upload.SaveRetryCount = 0
		task.Upload.LastSaveError = ""
		task.UpdatedAt = now
		task.FinishedAt = nil
		clearTaskError(task)
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(taskID, "info", "task recovered from interrupted upload with resume context"); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) RecoverCompletedDownload(ctx context.Context, taskID string) (model.Task, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return model.Task{}, err
	}
	if ok, _ := hasReusableLocalFile(task); !ok {
		return s.MarkDownloadFailedWithDetails(ctx, taskID, "recovery", "download_file_missing", "download completed but local file is invalid during recovery")
	}

	return s.MoveTaskToUploadPending(ctx, taskID)
}

func (s *TaskService) RetryTask(ctx context.Context, id string) (model.Task, error) {
	task, err := s.GetTask(ctx, id)
	if err != nil {
		return model.Task{}, err
	}
	previousStatus, previousRetry := task.Status, task.RetryCount
	unusableSession := task.Result.ErrorCode == "upload_session_expired" || task.Result.ErrorCode == "local_file_changed"
	saveOnly := task.Status == model.TaskStatusUploadFailed && task.Result.ErrorStage == "save" && task.Upload.FileID != "" && task.Target.ItemID > 0

	switch task.Status {
	case model.TaskStatusCanceled, model.TaskStatusDownloadFailed, model.TaskStatusUploadFailed, model.TaskStatusCompleted:
	default:
		return model.Task{}, newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot be retried", task.Status))
	}

	refreshedRawURL := false
	if previousStatus == model.TaskStatusDownloadFailed {
		if _, refreshed, refreshErr := s.RefreshTaskRawURL(ctx, task.ID); refreshErr == nil {
			refreshedRawURL = refreshed
			if refreshed {
				task, err = s.GetTask(ctx, task.ID)
				if err != nil {
					return model.Task{}, err
				}
			}
		}
	}

	reuseLocalFile, localFileSize := hasReusableLocalFile(task)
	if !saveOnly && isDiskSource(task.Source.Type) && !reuseLocalFile {
		return model.Task{}, newTaskServiceError(http.StatusBadRequest, "本地/BT 源文件缺失或已变化，请恢复文件或重新扫描，不能作为网盘下载重试")
	}
	nextStatus := model.TaskStatusQueued
	if reuseLocalFile && (previousStatus == model.TaskStatusUploadFailed || previousStatus == model.TaskStatusCanceled ||
		(previousStatus == model.TaskStatusCompleted && isDiskSource(task.Source.Type))) {
		nextStatus = model.TaskStatusUploadPending
	}

	now := time.Now()
	task, err = s.store.UpdateTask(task.ID, func(task *model.Task) error {
		if task.Status != previousStatus || task.RetryCount != previousRetry {
			return newTaskServiceError(http.StatusConflict, "task changed before retry")
		}
		if saveOnly {
			nextStatus = model.TaskStatusSaving
		}
		task.Status = nextStatus
		task.RetryCount++
		clearTaskError(task)
		task.Download.Speed = 0
		if saveOnly {
			task.Upload.Status = "saving"
			task.Upload.Speed = 0
			task.Upload.SaveRetryCount = 0
			task.Upload.LastSaveError = ""
			task.UpdatedAt = now
			task.FinishedAt = nil
			return nil
		}

		if nextStatus == model.TaskStatusUploadPending {
			task.Download.Status = "complete"
			task.Download.TotalBytes = localFileSize
			task.Download.CompletedBytes = task.Download.TotalBytes
			task.Download.Progress = 100
		} else {
			task.Download.SaveDir = ""
			task.Download.LocalPath = ""
			task.Download.Status = ""
			task.Download.CompletedBytes = 0
			task.Download.Progress = 0
			task.Download.TotalBytes = maxInt64(task.Source.FileSize, task.Download.TotalBytes)
		}

		// Preserve upload context for resumable uploads when local file is reusable
		if !unusableSession && nextStatus == model.TaskStatusUploadPending && previousStatus != model.TaskStatusCompleted && hasResumableUploadContext(*task) {
			task.Upload.MediaID = ""
			task.Upload.Progress = 0
			task.Upload.Speed = 0
			task.Upload.Status = "pending"
			task.Upload.SaveRetryCount = 0
			task.Upload.LastSaveError = ""
		} else {
			task.Upload.FileID = ""
			task.Upload.UploadURL = ""
			task.Upload.SourceModTimeNS = 0
			task.Upload.UploadType = ""
			task.Upload.MultipartSizeMin = 0
			task.Upload.MultipartSizeMax = 0
			task.Upload.MultipartPresigns = nil
			task.Upload.MultipartParts = nil
			task.Upload.MediaID = ""
			task.Upload.UploadedBytes = 0
			task.Upload.Progress = 0
			task.Upload.Speed = 0
			task.Upload.Status = "pending"
			task.Upload.SaveRetryCount = 0
			task.Upload.LastSaveError = ""
		}
		if nextStatus == model.TaskStatusUploadPending {
			task.Upload.TotalBytes = localFileSize
		} else {
			task.Upload.TotalBytes = 0
		}
		task.UpdatedAt = now
		task.FinishedAt = nil
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicateBTTask) {
			return model.Task{}, newTaskServiceError(http.StatusConflict, err.Error())
		}
		return model.Task{}, err
	}
	logMessage := fmt.Sprintf(
		"task retried from %s; reused_local_file=%t; raw_url_refreshed=%t; next_status=%s",
		previousStatus,
		reuseLocalFile && nextStatus == model.TaskStatusUploadPending,
		refreshedRawURL,
		nextStatus,
	)
	if err := s.appendTaskLog(task.ID, "info", logMessage); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) CancelTask(ctx context.Context, id string) (model.Task, error) {
	// Persist the terminal transition before waking the worker. Hold the run
	// registry lock so a new retry cannot receive its predecessor's cancel.
	s.runMu.Lock()
	defer s.runMu.Unlock()
	current, err := s.GetTask(ctx, id)
	if err != nil || current.Status == model.TaskStatusCanceled {
		return current, err
	}
	downloadStatus, message := current.Download.Status, "task canceled by user"
	switch current.Status {
	case model.TaskStatusQueued:
		downloadStatus = "queued"
	case model.TaskStatusDownloading:
		downloadStatus = "removed"
	case model.TaskStatusUploading, model.TaskStatusSaving:
		message = "upload cancel requested; remote partial upload may remain"
	case model.TaskStatusUploadPending, model.TaskStatusDownloadFailed, model.TaskStatusUploadFailed:
	default:
		return model.Task{}, newTaskServiceError(http.StatusBadRequest, fmt.Sprintf("task status %q cannot be canceled", current.Status))
	}
	task, err := s.markTaskCanceled(current, downloadStatus, message)
	if err == nil {
		if handle := s.runCancel[task.ID]; handle != nil {
			handle.cancel()
		}
	}
	return task, err
}

func (s *TaskService) GetEmosAccess(_ context.Context) (client.EmosAccess, model.AppConfig, error) {
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return client.EmosAccess{}, model.AppConfig{}, err
	}
	if strings.TrimSpace(cfg.Emos.BaseURL) == "" {
		return client.EmosAccess{}, model.AppConfig{}, newTaskServiceError(http.StatusInternalServerError, "emos base_url is required")
	}
	if strings.TrimSpace(cfg.Emos.Token) == "" {
		return client.EmosAccess{}, model.AppConfig{}, newTaskServiceError(http.StatusInternalServerError, "emos token is required")
	}

	return client.EmosAccess{
		BaseURL: cfg.Emos.BaseURL,
		Token:   cfg.Emos.Token,
	}, cfg, nil
}

func (s *TaskService) GetOpenListAccess(_ context.Context) (client.OpenListAccess, model.AppConfig, error) {
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return client.OpenListAccess{}, model.AppConfig{}, err
	}
	if strings.TrimSpace(cfg.OpenList.BaseURL) == "" {
		return client.OpenListAccess{}, model.AppConfig{}, newTaskServiceError(http.StatusInternalServerError, "openlist base_url is required")
	}

	return client.OpenListAccess{
		BaseURL:  cfg.OpenList.BaseURL,
		Username: cfg.OpenList.Username,
		Password: cfg.OpenList.Password,
		Token:    cfg.OpenList.Token,
	}, cfg, nil
}

func (s *TaskService) SetTaskError(_ context.Context, taskID string, stage, code, message string) (model.Task, error) {
	now := time.Now()
	return s.store.UpdateTask(taskID, func(task *model.Task) error {
		applyTaskError(task, now, stage, code, message)
		task.UpdatedAt = now
		return nil
	})
}

func (s *TaskService) RefreshTaskRawURL(ctx context.Context, taskID string) (model.Task, bool, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return model.Task{}, false, err
	}
	if s.openListClient == nil || strings.TrimSpace(task.Source.Path) == "" {
		return task, false, nil
	}

	access, cfg, err := s.GetOpenListAccess(ctx)
	if err != nil {
		return model.Task{}, false, err
	}

	// Auto-login if username/password provided but no token
	if access.Token == "" && s.openListClient != nil {
		token, loginErr := s.openListClient.Login(ctx, access)
		if loginErr == nil {
			access.Token = token
		}
	}

	rawURL, err := s.openListClient.GetRawLink(ctx, access, task.Source.Path)
	if err != nil {
		return model.Task{}, false, err
	}
	rawURL = client.ResolveMaybeRelativeURL(cfg.OpenList.BaseURL, rawURL)
	if strings.TrimSpace(rawURL) == "" {
		return model.Task{}, false, errors.New("refreshed raw url is empty")
	}

	now := time.Now()
	task, err = s.store.UpdateTask(taskID, func(task *model.Task) error {
		task.Source.RawURL = rawURL
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return model.Task{}, false, err
	}

	if err := s.appendTaskLog(task.ID, "info", "raw url refreshed"); err != nil {
		return model.Task{}, false, err
	}
	return task, true, nil
}

func (s *TaskService) IsTaskCanceled(ctx context.Context, taskID string) (bool, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	return task.Status == model.TaskStatusCanceled, nil
}

func (s *TaskService) AddTaskLog(_ context.Context, taskID, level, message string) error {
	return s.appendTaskLog(taskID, level, message)
}

func (s *TaskService) appendTaskLog(taskID, level, message string) error {
	level = strings.TrimSpace(level)
	if level == "" {
		level = "info"
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "-"
	}
	return s.store.AppendTaskLog(taskID, model.TaskLogItem{
		ID:      utils.NewID("log"),
		Level:   level,
		Message: message,
		Time:    time.Now(),
	})
}

func (s *TaskService) markTaskCanceled(expected model.Task, downloadStatus, message string) (model.Task, error) {
	now := time.Now()
	task, err := s.store.UpdateTask(expected.ID, func(task *model.Task) error {
		if task.Status != expected.Status || task.RetryCount != expected.RetryCount {
			return newTaskServiceError(http.StatusConflict, "task phase changed during cancellation")
		}
		task.Status = model.TaskStatusCanceled
		task.Download.Status = downloadStatus
		task.Download.Speed = 0
		task.Upload.Speed = 0
		if task.Upload.Status != "" {
			task.Upload.Status = "canceled"
		}
		clearTaskError(task)
		task.UpdatedAt = now
		task.FinishedAt = &now
		return nil
	})
	if err != nil {
		return model.Task{}, err
	}
	if err := s.appendTaskLog(task.ID, "info", message); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func newTaskFromScan(scan model.ScanSession, item model.ScanItem, storage, localRootCfg, downloadDir string, keepLocalFile bool) model.Task {
	now := time.Now()
	title := strings.TrimSpace(item.SelectedTitle)
	if title == "" {
		title = item.FileName
	}
	if strings.TrimSpace(storage) == "" {
		storage = "default"
	}

	isLocal := isDiskSource(scan.Source)
	sourceType := "openlist"
	status := model.TaskStatusQueued
	localPath := ""
	downloadStatus := ""
	downloadProgress := float64(0)
	completedBytes := int64(0)
	uploadStatus := "pending"

	if isLocal {
		if strings.EqualFold(scan.Source, "bt") {
			sourceType = "bt"
		} else {
			sourceType = "local"
		}
		status = model.TaskStatusUploadPending
		// Resolve against local media root (same rules as LocalService.Root).
		localRoot := resolveLocalMediaRoot(localRootCfg, downloadDir)
		cleanRel := filepath.Clean(strings.TrimPrefix(filepath.Clean(item.OpenListPath), "/"))
		localPath = filepath.Join(localRoot, cleanRel)
		if scan.BTHash != "" {
			localPath = item.OpenListPath
		}
		downloadStatus = "complete"
		downloadProgress = 100
		completedBytes = item.FileSize
		uploadStatus = "pending"
	}

	return model.Task{
		ID:            utils.NewID("task"),
		ScanSessionID: scan.ID,
		ScanItemID:    item.ID,
		Status:        status,
		KeepLocalFile: keepLocalFile || sourceType == "bt",
		RetryCount:    0,
		Source: model.TaskSource{
			Type:        sourceType,
			Path:        item.OpenListPath,
			RawURL:      item.RawURL,
			FileName:    item.FileName,
			FileSize:    item.FileSize,
			BTHash:      scan.BTHash,
			BTFileIndex: item.BTFileIndex,
		},
		Parsed: model.TaskParsed{
			Season:    item.Parsed.Season,
			Episode:   item.Parsed.Episode,
			IsSpecial: item.Parsed.IsSpecial,
		},
		Target: model.TaskTarget{
			TMDBID:   scan.TMDBID,
			ItemType: item.SelectedItemType,
			ItemID:   item.SelectedItemID,
			Title:    title,
		},
		Download: model.TaskDownload{
			TotalBytes:     item.FileSize,
			CompletedBytes: completedBytes,
			LocalPath:      localPath,
			Status:         downloadStatus,
			Progress:       downloadProgress,
		},
		Upload: model.TaskUpload{
			Storage:    storage,
			TotalBytes: item.FileSize,
			Status:     uploadStatus,
		},
		Result:    model.TaskResult{},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func validateScanItemForTask(scan model.ScanSession, item model.ScanItem) string {
	if !item.Confirmed {
		return "scan item not confirmed"
	}
	if strings.TrimSpace(item.SelectedItemType) == "" {
		return "selected item_type is required"
	}
	if item.SelectedItemID <= 0 {
		return "selected item_id is required"
	}
	if !item.IsVideo {
		return "scan item is not a video file"
	}
	// Only OpenList scans require raw_url; local/BT files are already on disk
	if !isDiskSource(scan.Source) && strings.TrimSpace(item.RawURL) == "" {
		return "raw_url is required"
	}
	return ""
}

func findScanItem(scan model.ScanSession, itemID string) (model.ScanItem, bool) {
	for _, item := range scan.Items {
		if item.ID == itemID {
			return item, true
		}
	}
	return model.ScanItem{}, false
}

func buildDownloadFileName(task model.Task) string {
	return filepath.Base(task.ID) + "__" + filepath.Base(strings.ReplaceAll(task.Source.FileName, "\\", "/"))
}

func calculateProgress(completed, total int64) float64 {
	if total <= 0 {
		return 0
	}
	if completed >= total {
		return 100
	}
	return float64(completed) * 100 / float64(total)
}

func firstDownloadFilePath(status client.DownloadStatus) string {
	if len(status.Files) == 0 {
		return ""
	}
	return strings.TrimSpace(status.Files[0].Path)
}

func firstNonEmptyTaskString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func clearTaskError(task *model.Task) {
	task.Result.ErrorMessage = ""
	task.Result.ErrorStage = ""
	task.Result.ErrorCode = ""
	task.Result.LastErrorAt = nil
}

func applyTaskError(task *model.Task, at time.Time, stage, code, message string) {
	task.Result.ErrorMessage = strings.TrimSpace(message)
	task.Result.ErrorStage = strings.TrimSpace(stage)
	task.Result.ErrorCode = strings.TrimSpace(code)
	task.Result.LastErrorAt = &at
}

func hasReusableLocalFile(task model.Task) (bool, int64) {
	localPath := toContainerPath(strings.TrimSpace(task.Download.LocalPath))
	if localPath == "" {
		return false, 0
	}

	info, err := os.Stat(localPath)
	if err != nil || !info.Mode().IsRegular() {
		return false, 0
	}
	if info.Size() <= 0 {
		return false, 0
	}

	// Only a previously verified download (or an explicitly local source)
	// can skip network validation. A partial file may exceed the scan size.
	if task.Download.Status != "complete" || task.Download.TotalBytes <= 0 || info.Size() != task.Download.TotalBytes {
		return false, info.Size()
	}

	return true, info.Size()
}

func hasResumableUploadContext(task model.Task) bool {
	if strings.TrimSpace(task.Upload.FileID) == "" {
		return false
	}
	return strings.TrimSpace(task.Upload.UploadURL) != "" || len(task.Upload.MultipartPresigns) > 0
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// resolveLocalMediaRoot uses the same rules as LocalService.Root.
func resolveLocalMediaRoot(localRoot, downloadDir string) string {
	dataRoot := ""
	if strings.HasSuffix(filepath.Clean(downloadDir), string(filepath.Separator)+"downloads") {
		dataRoot = filepath.Dir(downloadDir)
	}
	return ResolveLocalMediaRoot(localRoot, downloadDir, dataRoot)
}

func newTaskServiceError(code int, message string) error {
	return &TaskServiceError{Code: code, Message: message}
}

func taskSeason(task model.Task) int {
	if task.Parsed.Season != nil {
		return *task.Parsed.Season
	}
	return 999
}

func taskEpisode(task model.Task) int {
	if task.Parsed.Episode != nil {
		return *task.Parsed.Episode
	}
	return 999
}
