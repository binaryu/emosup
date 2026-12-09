package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
)

var errTaskCanceled = errors.New("task canceled")

const maxMultipartUploadWorkers = 10

type UploadExecutor struct {
	taskService *TaskService
	emosClient  client.EmosClient
	eventBus    *eventbus.Bus
	tuner       *Tuner
}

func NewUploadExecutor(taskService *TaskService, emosClient client.EmosClient, eventBus *eventbus.Bus, tuner *Tuner) *UploadExecutor {
	return &UploadExecutor{
		taskService: taskService,
		emosClient:  emosClient,
		eventBus:    eventBus,
		tuner:       tuner,
	}
}

// tuned returns the auto-tuned upload floors (chunk MB and part concurrency)
// raised above the user-configured values, or the user values when tuning is off.
func (e *UploadExecutor) tuned(chunkMB, parts int) (int, int) {
	if e.tuner != nil {
		if snap := e.tuner.Snapshot(); snap.Enabled {
			if snap.UploadChunkMB > chunkMB {
				chunkMB = snap.UploadChunkMB
			}
			if snap.UploadParts > parts {
				parts = snap.UploadParts
			}
		}
	}
	return chunkMB, parts
}

func (e *UploadExecutor) isCanceledUpload(ctx context.Context, taskID string) bool {
	if ctx.Err() != nil {
		return true
	}
	canceled, err := e.taskService.IsTaskCanceled(ctx, taskID)
	return err == nil && canceled
}

func (e *UploadExecutor) isStaleUploadAttempt(ctx context.Context, taskID string, retryCount int) bool {
	task, err := e.taskService.GetTask(ctx, taskID)
	if err != nil {
		return ctx.Err() != nil
	}
	return task.RetryCount != retryCount || task.Status != model.TaskStatusUploading
}

func (e *UploadExecutor) Execute(parent context.Context, taskID string) (result error) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Hour)
	defer cancel()
	unregister := e.taskService.RegisterTaskRun(taskID, cancel)
	defer unregister()
	defer func() {
		if ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			_, markErr := e.taskService.MarkUploadFailedWithDetails(context.Background(), taskID, "upload", "upload_timeout", "upload execution timed out")
			result = errors.Join(context.DeadlineExceeded, markErr)
		}
	}()

	task, err := e.taskService.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.Paused {
		return nil
	}

	access, cfg, err := e.taskService.GetEmosAccess(ctx)
	if err != nil {
		if task.Status == model.TaskStatusUploadPending || task.Status == model.TaskStatusSaving {
			_, _ = e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "system", "upload_token_failed", err.Error())
		}
		return err
	}

	chunkMB, parts := e.tuned(cfg.Worker.UploadChunkSizeMB, cfg.Worker.UploadPartConcurrency)
	chunkSize := int64(chunkMB) * 1024 * 1024
	if chunkSize <= 0 {
		chunkSize = 8 * 1024 * 1024
	}

	saveRetryInterval := time.Duration(cfg.Worker.SaveRetryIntervalSeconds) * time.Second
	if saveRetryInterval <= 0 {
		saveRetryInterval = 25 * time.Second
	}

	saveRetryMaxAttempts := cfg.Worker.SaveRetryMaxAttempts
	if saveRetryMaxAttempts <= 0 {
		saveRetryMaxAttempts = 8
	}

	switch task.Status {
	case model.TaskStatusUploadPending:
		// For retried uploads with existing upload context, resume from where we left off
		task, err = e.uploadFile(ctx, task, access, chunkSize, clampUploadPartConcurrency(parts))
		if err != nil {
			if errors.Is(err, errTaskCanceled) || e.isCanceledUpload(ctx, taskID) {
				return nil
			}
			return err
		}
	case model.TaskStatusSaving:
	default:
		return nil
	}

	return e.saveWithRetry(ctx, task, access, saveRetryInterval, saveRetryMaxAttempts)
}

func (e *UploadExecutor) uploadFile(ctx context.Context, task model.Task, access client.EmosAccess, chunkSize int64, maxWorkers int) (model.Task, error) {
	localPath := toContainerPath(strings.TrimSpace(task.Download.LocalPath))
	if localPath == "" {
		_, err := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "local_file_missing", "local file path is empty")
		return model.Task{}, firstNonNil(err, errors.New("local file path is empty"))
	}

	info, err := os.Stat(localPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "local_file_missing", "local file does not exist")
			return model.Task{}, firstNonNil(markErr, err)
		}
		_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "local_file_missing", "failed to stat local file: "+err.Error())
		return model.Task{}, firstNonNil(markErr, err)
	}

	if task.Source.Type == "local" && !pathInside(canonicalFilePath(NewLocalService(e.taskService.store).Root()), canonicalFilePath(localPath)) {
		err := errors.New("local source no longer belongs to the configured media root")
		_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "local_file_changed", err.Error())
		return model.Task{}, firstNonNil(markErr, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || (task.Download.TotalBytes > 0 && info.Size() != task.Download.TotalBytes) ||
		(task.Source.BTHash != "" && canonicalFilePath(localPath) != localPath) {
		err := errors.New("local upload source has changed; restore the verified file or rescan")
		_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "local_file_changed", err.Error())
		return model.Task{}, firstNonNil(markErr, err)
	}
	task, err = e.taskService.PrepareTaskUpload(ctx, task.ID, info.Size())
	if err != nil {
		return model.Task{}, err
	}
	resuming := hasResumableUploadContext(task)
	if resuming && task.Upload.UploadType == "google_drive" &&
		(task.Upload.SourceModTimeNS == 0 || task.Upload.SourceModTimeNS != info.ModTime().UnixNano()) {
		// A Drive offset authenticates the remote prefix, not the local file.
		// A changed or unversioned source needs a new file_id and session.
		resuming = false
	}
	if !resuming {
		tokenResult, tokenErr := e.emosClient.GetUploadToken(ctx, access, client.EmosUploadTokenRequest{
			ResourceType: "video",
			FileType:     detectUploadMimeType(localPath),
			FileName:     filepath.Base(localPath),
			FileSize:     info.Size(),
			FileStorage:  task.Upload.Storage,
		})
		if tokenErr != nil {
			if e.isCanceledUpload(ctx, task.ID) {
				return model.Task{}, errTaskCanceled
			}
			_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "upload_token_failed", "upload token failed: "+tokenErr.Error())
			return model.Task{}, firstNonNil(markErr, tokenErr)
		}

		task, err = e.taskService.SetUploadContext(ctx, task.ID, tokenResult, info.ModTime().UnixNano())
		if err != nil {
			return model.Task{}, err
		}
	}

	uploadType := strings.ToLower(strings.TrimSpace(task.Upload.UploadType))
	switch uploadType {
	case "", "onedrive", "r2", "google_drive":
		if uploadType == "" {
			uploadType = "onedrive"
		}
		// Resume from existing progress if we have upload context and bytes already sent
		failureCode := "upload_put_failed"
		offset := task.Upload.UploadedBytes
		if uploadType == "r2" {
			offset = 0
		}
		if uploadType != "google_drive" && offset > 0 && offset < info.Size() {
			log.Printf("upload resuming: task=%s from byte %d/%d", task.ID, offset, info.Size())
		}

		err = e.uploadSequential(ctx, task, uploadType, task.Upload.UploadURL, localPath, chunkSize, info.Size(), offset)
		if err == nil && uploadType == "google_drive" {
			after, statErr := os.Stat(localPath)
			if statErr != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
				failureCode = "local_file_changed"
				err = errors.New("local file changed during Google Drive upload; rescan before saving")
			}
		}
		if err != nil {
			if errors.Is(err, errTaskCanceled) || e.isCanceledUpload(ctx, task.ID) || e.isStaleUploadAttempt(ctx, task.ID, task.RetryCount) {
				return task, errTaskCanceled
			}
			_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", uploadFailureCode(err, failureCode), "upload put failed: "+err.Error())
			return model.Task{}, firstNonNil(markErr, err)
		}
	case "multipart":
		if err := e.uploadMultipart(ctx, task, access, chunkSize, info.Size(), localPath, maxWorkers, task.RetryCount, resuming); err != nil {
			if errors.Is(err, errTaskCanceled) || e.isCanceledUpload(ctx, task.ID) || e.isStaleUploadAttempt(ctx, task.ID, task.RetryCount) {
				return task, errTaskCanceled
			}
			_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", uploadFailureCode(err, "multipart_upload_failed"), "multipart upload failed: "+err.Error())
			return model.Task{}, firstNonNil(markErr, err)
		}
	default:
		_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "upload", "unsupported_upload_type", "unsupported emos upload type: "+uploadType)
		return model.Task{}, firstNonNil(markErr, errors.New("unsupported emos upload type: "+uploadType))
	}

	task, err = e.taskService.MarkUploadSaving(ctx, task.ID)
	if err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func uploadFailureCode(err error, fallback string) string {
	if errors.Is(err, client.ErrUploadSessionExpired) {
		return "upload_session_expired"
	}
	return fallback
}

func (e *UploadExecutor) uploadSequential(ctx context.Context, task model.Task, uploadType, uploadURL, localPath string, chunkSize, fileSize, offset int64) error {
	progress, err := e.startUploadProgress(ctx, task, fileSize, offset)
	if err != nil {
		return err
	}
	defer progress.close()
	err = e.emosClient.UploadFile(progress.ctx, uploadType, uploadURL, localPath, chunkSize, offset, func(ack client.EmosUploadProgress) error {
		if ack.TotalBytes != fileSize {
			return fmt.Errorf("upload acknowledgement total %d differs from file size %d", ack.TotalBytes, fileSize)
		}
		if ack.Restored {
			return progress.restore(ack.UploadedBytes)
		}
		// All protocols use the same clocked estimator, not a chunk-local speed.
		return progress.acknowledge(ack.UploadedBytes, nil)
	}, progress.recordSent)
	return progress.stop(err)
}

func (e *UploadExecutor) uploadMultipart(ctx context.Context, task model.Task, access client.EmosAccess, configuredChunkSize, fileSize int64, localPath string, maxWorkers int, retryCount int, resuming bool) error {
	chunkSize, numChunks, err := resolveMultipartChunkSize(task, configuredChunkSize, fileSize)
	if err != nil {
		return err
	}

	presigns := task.Upload.MultipartPresigns
	allowTokenRefresh := resuming

	legacyGeometry := (len(presigns) > 0 || len(task.Upload.MultipartParts) > 0) &&
		(task.Upload.MultipartSizeMin <= 0 || task.Upload.MultipartSizeMin != task.Upload.MultipartSizeMax)
	if legacyGeometry || (len(presigns) > 0 && len(presigns) != numChunks) {
		log.Printf("multipart geometry uncertain or stale: task=%s stored=%d expected=%d, refreshing upload context", task.ID, len(presigns), numChunks)
		updated, refreshedChunkSize, refreshedChunkCount, refreshErr := e.refreshMultipartUploadContext(ctx, task, access, configuredChunkSize, fileSize, localPath)
		if refreshErr != nil {
			return refreshErr
		}
		task = updated
		chunkSize = refreshedChunkSize
		numChunks = refreshedChunkCount
		presigns = task.Upload.MultipartPresigns
		allowTokenRefresh = false
	}

	if len(presigns) == 0 {
		refreshed, _, requestErr := e.requestMultipartPresigns(ctx, task, access, chunkSize, numChunks)
		if requestErr != nil {
			if !allowTokenRefresh {
				return requestErr
			}
			log.Printf("multipart presign request failed for saved context: task=%s err=%v, refreshing upload context", task.ID, requestErr)
			refreshed, refreshedChunkSize, refreshedChunkCount, refreshErr := e.refreshMultipartUploadContext(ctx, task, access, configuredChunkSize, fileSize, localPath)
			if refreshErr != nil {
				return fmt.Errorf("refresh upload context after presign failure: %w", refreshErr)
			}
			task = refreshed
			chunkSize = refreshedChunkSize
			numChunks = refreshedChunkCount
			presigns = task.Upload.MultipartPresigns
		} else {
			task = refreshed
			presigns = task.Upload.MultipartPresigns
		}
	}

	if len(presigns) != numChunks {
		return errors.New("multipart presign count does not match file chunk count")
	}

	sort.Slice(presigns, func(i, j int) bool {
		return presigns[i].Number < presigns[j].Number
	})

	uploaded := make(map[int]model.UploadMultipartPart, len(task.Upload.MultipartParts))
	for _, part := range task.Upload.MultipartParts {
		if part.Number > 0 {
			uploaded[part.Number] = part
		}
	}

	jobs := make([]int, 0, len(presigns))
	for idx, presign := range presigns {
		if presign.Number != idx+1 {
			return errors.New("multipart presign numbers must be unique and consecutive")
		}
		startByte := int64(presign.Number-1) * chunkSize
		if startByte >= fileSize {
			return errors.New("multipart presign is outside local file range")
		}

		if part, ok := uploaded[presign.Number]; ok && strings.TrimSpace(part.ETag) != "" {
			continue
		}
		jobs = append(jobs, idx)
	}

	completedBytes := int64(0)
	for _, presign := range presigns {
		if part, ok := uploaded[presign.Number]; ok && strings.TrimSpace(part.ETag) != "" {
			completedBytes += partSizeForMultipartPresign(presign.Number, chunkSize, fileSize)
		}
	}

	progress, err := e.startUploadProgress(ctx, task, fileSize, completedBytes)
	if err != nil {
		return err
	}
	defer progress.close()
	var firstErr error

	if len(jobs) > 0 {
		workerCount := clampUploadPartConcurrency(maxWorkers)
		if workerCount > len(jobs) {
			workerCount = len(jobs)
		}

		pending := make(chan int, len(jobs))
		for _, idx := range jobs {
			pending <- idx
		}
		close(pending)

		workerCtx, stopWorkers := context.WithCancel(progress.ctx)
		defer stopWorkers()

		var wg sync.WaitGroup
		var stateMu sync.Mutex

		recordWorkerError := func(workerErr error) {
			stateMu.Lock()
			defer stateMu.Unlock()
			if firstErr != nil {
				return
			}
			if ctx.Err() != nil {
				firstErr = errTaskCanceled
			} else {
				firstErr = workerErr
			}
			stopWorkers()
		}

		worker := func() {
			defer wg.Done()
			for idx := range pending {
				if workerCtx.Err() != nil {
					return
				}

				presign := presigns[idx]
				startByte := int64(presign.Number-1) * chunkSize
				partSize := partSizeForMultipartPresign(presign.Number, chunkSize, fileSize)

				if canceled, cancelErr := e.taskService.IsTaskCanceled(workerCtx, task.ID); cancelErr != nil {
					recordWorkerError(cancelErr)
					return
				} else if canceled {
					recordWorkerError(errTaskCanceled)
					return
				}

				etag, uploadErr := e.emosClient.UploadMultipartPartWithProgress(workerCtx, client.EmosMultipartPart{
					Number:    presign.Number,
					UploadURL: presign.UploadURL,
				}, localPath, startByte, partSize, progress.recordSent)
				if uploadErr != nil {
					if workerCtx.Err() != nil || e.isStaleUploadAttempt(workerCtx, task.ID, retryCount) {
						recordWorkerError(errTaskCanceled)
						return
					}
					recordWorkerError(uploadErr)
					return
				}

				part := model.UploadMultipartPart{
					Number:    presign.Number,
					UploadURL: presign.UploadURL,
					ETag:      etag,
				}
				if workerCtx.Err() != nil {
					return
				}
				syncErr := progress.acknowledge(partSize, &part)
				if syncErr != nil {
					if workerCtx.Err() != nil || e.isStaleUploadAttempt(workerCtx, task.ID, retryCount) {
						recordWorkerError(errTaskCanceled)
						return
					}
					recordWorkerError(syncErr)
					return
				}

				stateMu.Lock()
				uploaded[presign.Number] = part
				stateMu.Unlock()
			}
		}

		for i := 0; i < workerCount; i++ {
			wg.Add(1)
			go worker()
		}
		wg.Wait()
	}
	if err := progress.stop(firstErr); err != nil {
		return err
	}

	parts := make([]client.EmosMultipartPart, 0, len(presigns))
	for _, presign := range presigns {
		part, ok := uploaded[presign.Number]
		if !ok || strings.TrimSpace(part.ETag) == "" {
			return errors.New("multipart upload is incomplete")
		}
		parts = append(parts, client.EmosMultipartPart{
			Number: presign.Number,
			ETag:   part.ETag,
		})
	}
	return e.emosClient.CompleteMultipart(ctx, access, task.Upload.FileID, parts)
}

func clampUploadPartConcurrency(value int) int {
	if value <= 0 {
		return 3
	}
	if value > maxMultipartUploadWorkers {
		return maxMultipartUploadWorkers
	}
	return value
}

func resolveMultipartChunkSize(task model.Task, configuredChunkSize, fileSize int64) (int64, int, error) {
	chunkSize := configuredChunkSize
	if task.Upload.MultipartSizeMin > 0 || task.Upload.MultipartSizeMax > 0 {
		if task.Upload.MultipartSizeMin > 0 && chunkSize < task.Upload.MultipartSizeMin {
			chunkSize = task.Upload.MultipartSizeMin
		}
		if task.Upload.MultipartSizeMax > 0 && chunkSize > task.Upload.MultipartSizeMax {
			chunkSize = task.Upload.MultipartSizeMax
		}
	}
	if chunkSize <= 0 {
		return 0, 0, errors.New("multipart chunk size must be positive")
	}
	numChunks := int((fileSize + chunkSize - 1) / chunkSize)
	if numChunks <= 0 {
		return 0, 0, errors.New("multipart file chunk count must be positive")
	}
	return chunkSize, numChunks, nil
}

func (e *UploadExecutor) requestMultipartPresigns(ctx context.Context, task model.Task, access client.EmosAccess, chunkSize int64, numChunks int) (model.Task, []model.UploadMultipartPart, error) {
	clientPresigns, err := e.emosClient.RequestMultipartPresigns(ctx, access, task.Upload.FileID, numChunks)
	if err != nil {
		return model.Task{}, nil, err
	}
	presigns := make([]model.UploadMultipartPart, 0, len(clientPresigns))
	for _, part := range clientPresigns {
		presigns = append(presigns, model.UploadMultipartPart{
			Number:    part.Number,
			UploadURL: part.UploadURL,
			ETag:      part.ETag,
		})
	}
	updated, err := e.taskService.SetMultipartPresigns(ctx, task.ID, chunkSize, presigns)
	if err != nil {
		return model.Task{}, nil, err
	}
	return updated, updated.Upload.MultipartPresigns, nil
}

func (e *UploadExecutor) refreshMultipartUploadContext(ctx context.Context, task model.Task, access client.EmosAccess, configuredChunkSize, fileSize int64, localPath string) (model.Task, int64, int, error) {
	tokenResult, tokenErr := e.emosClient.GetUploadToken(ctx, access, client.EmosUploadTokenRequest{
		ResourceType: "video",
		FileType:     detectUploadMimeType(localPath),
		FileName:     filepath.Base(localPath),
		FileSize:     fileSize,
		FileStorage:  task.Upload.Storage,
	})
	if tokenErr != nil {
		return model.Task{}, 0, 0, fmt.Errorf("upload token refresh failed: %w", tokenErr)
	}

	updated, err := e.taskService.SetUploadContext(ctx, task.ID, tokenResult, 0)
	if err != nil {
		return model.Task{}, 0, 0, err
	}
	if strings.ToLower(strings.TrimSpace(updated.Upload.UploadType)) != "multipart" {
		return model.Task{}, 0, 0, fmt.Errorf("refreshed upload type is %q, expected multipart", updated.Upload.UploadType)
	}

	chunkSize, numChunks, err := resolveMultipartChunkSize(updated, configuredChunkSize, fileSize)
	if err != nil {
		return model.Task{}, 0, 0, err
	}
	requested, _, requestErr := e.requestMultipartPresigns(ctx, updated, access, chunkSize, numChunks)
	if requestErr != nil {
		return model.Task{}, 0, 0, fmt.Errorf("multipart presign request after token refresh failed: %w", requestErr)
	}
	return requested, chunkSize, numChunks, nil
}

func partSizeForMultipartPresign(number int, chunkSize, fileSize int64) int64 {
	startByte := int64(number-1) * chunkSize
	if startByte >= fileSize {
		return 0
	}
	if remaining := fileSize - startByte; remaining < chunkSize {
		return remaining
	}
	return chunkSize
}

func (e *UploadExecutor) saveWithRetry(ctx context.Context, task model.Task, access client.EmosAccess, interval time.Duration, maxAttempts int) error {
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if canceled, err := e.taskService.IsTaskCanceled(ctx, task.ID); err != nil {
			return err
		} else if canceled {
			return nil
		}

		result, err := e.emosClient.SaveVideo(ctx, access, client.EmosSaveVideoRequest{
			ItemType: task.Target.ItemType,
			ItemID:   task.Target.ItemID,
			FileID:   task.Upload.FileID,
		})
		if err == nil {
			completed, completeErr := e.taskService.MarkUploadCompleted(ctx, task.ID, result.MediaID)
			if completeErr != nil {
				return completeErr
			}
			// Only clean up after recording success, using the same BT/shared
			// file retention policy as task deletion.
			e.taskService.removeTaskDownloadedFiles(completed)
			return nil
		}

		message := strings.TrimSpace(err.Error())
		if message == "" {
			message = "unknown save error"
		}

		switch classifySaveError(err) {
		case SaveErrorKindRetryableWaiting:
			if _, retryErr := e.taskService.RecordSaveRetry(ctx, task.ID, message); retryErr != nil {
				return retryErr
			}
			if attempt == maxAttempts {
				_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "save", "save_wait_timeout", "save timeout after retries: "+message)
				return firstNonNil(markErr, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(interval):
			}
		case SaveErrorKindRetryableTemporary:
			if _, retryErr := e.taskService.RecordSaveRetry(ctx, task.ID, message); retryErr != nil {
				return retryErr
			}
			if attempt == maxAttempts {
				_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "save", "save_wait_timeout", "save temporary failure after retries: "+message)
				return firstNonNil(markErr, err)
			}
			wait := interval * time.Duration(attempt)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		default:
			_, markErr := e.taskService.MarkUploadFailedWithDetails(ctx, task.ID, "save", "save_fatal_error", "save failed: "+message)
			return firstNonNil(markErr, err)
		}
	}

	return nil
}

func detectUploadMimeType(filePath string) string {
	fileType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filePath)))
	if fileType == "" {
		return "application/octet-stream"
	}
	return fileType
}

func firstNonNil(primary error, fallback error) error {
	if primary != nil {
		return primary
	}
	return fallback
}
