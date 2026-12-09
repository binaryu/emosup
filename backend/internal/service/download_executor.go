package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
	"emosup/backend/internal/utils"
)

var (
	// Optional legacy: map host paths stored in old configs into the container.
	// Set EMOSUP_DOWNLOADS_HOST only if config.json still contains host absolute paths.
	downloadHostPath      string
	downloadContainerPath string
)

func initDownloadPaths() {
	// Optional: only needed when config still stores host absolute paths from outside Docker.
	downloadContainerPath = strings.TrimSpace(os.Getenv("EMOSUP_DOWNLOADS_DIR"))
	downloadHostPath = strings.TrimSpace(os.Getenv("EMOSUP_DOWNLOADS_HOST"))
}

// toContainerPath rewrites legacy host download paths to the in-container path.
// Modern configs already store container paths, so this is a no-op.
func toContainerPath(path string) string {
	if downloadHostPath == "" || downloadContainerPath == "" || downloadHostPath == downloadContainerPath {
		return path
	}
	if strings.HasPrefix(path, downloadHostPath) {
		return downloadContainerPath + strings.TrimPrefix(path, downloadHostPath)
	}
	return path
}

type DownloadExecutor struct {
	taskService    *TaskService
	openListClient client.OpenListClient
	eventBus       *eventbus.Bus
	tuner          *Tuner
}

func NewDownloadExecutor(taskService *TaskService, openListClient client.OpenListClient, eventBus *eventbus.Bus, tuner *Tuner) *DownloadExecutor {
	initDownloadPaths()
	return &DownloadExecutor{
		taskService:    taskService,
		openListClient: openListClient,
		eventBus:       eventBus,
		tuner:          tuner,
	}
}

func getFreeDiskSpace(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	}
	if n < 1024*1024*1024 {
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%.2fGB", float64(n)/(1024*1024*1024))
}

func responseSnippet(body io.Reader, limit int64) string {
	if body == nil || limit <= 0 {
		return ""
	}
	data, _ := io.ReadAll(io.LimitReader(body, limit))
	return strings.TrimSpace(strings.ReplaceAll(string(data), "\n", " "))
}

func summarizeURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return "invalid-url"
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	return parsed.Scheme + "://" + parsed.Host + path
}

func isOpenListDownloadTarget(rawURL, baseURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if !parsed.IsAbs() {
		return true
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, base.Host)
}

func applyDownloadHeaders(req *http.Request, rawURL string, access client.OpenListAccess, cfg model.AppConfig) bool {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Accept", "*/*")

	if !isOpenListDownloadTarget(rawURL, cfg.OpenList.BaseURL) {
		return false
	}

	req.Header.Set("Referer", strings.TrimRight(cfg.OpenList.BaseURL, "/")+"/")
	if access.Token != "" {
		req.Header.Set("Authorization", access.Token)
	}
	return true
}

func (e *DownloadExecutor) taskLog(ctx context.Context, taskID, level, message string) {
	if e == nil || e.taskService == nil {
		return
	}
	if err := e.taskService.AddTaskLog(ctx, taskID, level, message); err != nil {
		log.Printf("append task log failed: task=%s level=%s err=%v", taskID, level, err)
	}
}

func (e *DownloadExecutor) Execute(ctx context.Context, taskID string) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	// Register the run so a user cancel actually stops the in-flight download.
	unregister := e.taskService.RegisterTaskRun(taskID, cancel)
	defer func() {
		unregister()
		cancel()
	}()

	task, err := e.taskService.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	return e.downloadDirect(ctx, task)
}

func (e *DownloadExecutor) RecoverTask(ctx context.Context, task model.Task) (bool, error) {
	switch task.Status {
	case model.TaskStatusDownloading:
		// Direct download: complete if local file is already good.
		if ok, size := hasReusableLocalFile(task); ok {
			_, err := e.taskService.MarkDownloadCompleted(ctx, task.ID, client.DownloadStatus{
				Status:          "complete",
				TotalLength:     size,
				CompletedLength: size,
				Files:           []client.DownloadFile{{Path: task.Download.LocalPath}},
			})
			return false, err
		}
		// Incomplete — re-queue so scheduler restarts direct download.
		_, err := e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "recovery", "download_interrupted", "direct download interrupted during recovery; retry to restart")
		if _, retryErr := e.taskService.RetryTask(ctx, task.ID); retryErr == nil {
			log.Printf("recovery re-queued direct-download task: %s", task.ID)
			return true, nil
		} else {
			log.Printf("recovery failed to re-queue task %s: %v", task.ID, retryErr)
		}
		return false, err
	case model.TaskStatusDownloadCompleted:
		_, err := e.taskService.RecoverCompletedDownload(ctx, task.ID)
		return false, err
	default:
		return false, nil
	}
}

func (e *DownloadExecutor) needsDirectDownload(ctx context.Context, task model.Task) bool {
	path := strings.TrimPrefix(task.Source.Path, "/")
	firstDir := strings.SplitN(path, "/", 2)[0]
	if firstDir == "" {
		return false
	}

	cfg, err := e.taskService.LoadConfig(ctx)
	if err != nil {
		log.Printf("needsDirectDownload: failed to load config: %v", err)
		return false
	}

	backends := strings.TrimSpace(cfg.Worker.ProxyBackends)
	if backends == "" {
		backends = "quark,夸克" // default for existing configs
	}

	for _, name := range strings.Split(backends, ",") {
		if strings.EqualFold(strings.TrimSpace(name), firstDir) {
			log.Printf("needsDirectDownload: matched %s", firstDir)
			return true
		}
	}
	log.Printf("needsDirectDownload: no match for %s (backends=%s)", firstDir, backends)
	return false
}

func (e *DownloadExecutor) downloadDirect(ctx context.Context, task model.Task) error {
	log.Printf("[download] start: task=%s path=%s", task.ID, task.Source.Path)
	e.taskLog(ctx, task.ID, "info", "direct download started: "+task.Source.Path)

	// Prepare download
	task, err := e.taskService.PrepareTaskDownload(ctx, task.ID)
	if err != nil {
		e.taskLog(ctx, task.ID, "error", "prepare direct download failed: "+err.Error())
		return err
	}

	// Check disk space
	freeBytes, diskErr := getFreeDiskSpace(task.Download.SaveDir)
	if diskErr != nil {
		log.Printf("[download] disk check failed: task=%s dir=%s err=%v", task.ID, task.Download.SaveDir, diskErr)
		e.taskLog(ctx, task.ID, "warn", "disk check failed: "+diskErr.Error())
	}
	if task.Download.TotalBytes > 0 && freeBytes > 0 && freeBytes < task.Download.TotalBytes+500*1024*1024 {
		message := fmt.Sprintf("磁盘不足: 需%.1fG 可用%.1fG", float64(task.Download.TotalBytes)/1e9, float64(freeBytes)/1e9)
		_, _ = e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "download", "insufficient_disk_space", message)
		return fmt.Errorf("insufficient disk space")
	}
	log.Printf("[download] disk ok: task=%s free=%.1fG", task.ID, float64(freeBytes)/1e9)

	// Get OpenList access
	cfg, err := e.taskService.LoadConfig(ctx)
	if err != nil {
		return err
	}
	access := client.OpenListAccess{
		BaseURL:  cfg.OpenList.BaseURL,
		Username: cfg.OpenList.Username,
		Password: cfg.OpenList.Password,
		Token:    cfg.OpenList.Token,
	}

	// Login if needed
	if e.openListClient != nil && access.Token == "" && access.Username != "" {
		if token, loginErr := e.openListClient.Login(ctx, access); loginErr == nil {
			access.Token = token
			log.Printf("[download] login ok: task=%s", task.ID)
		} else {
			log.Printf("[download] login failed: task=%s err=%v", task.ID, loginErr)
			e.taskLog(ctx, task.ID, "warn", "OpenList login failed, continue with existing credentials: "+loginErr.Error())
		}
	}

	// Get the actual CDN download URL from OpenList. Tests and imported tasks may only have RawURL.
	rawURL := strings.TrimSpace(task.Source.RawURL)
	if e.openListClient != nil {
		refreshedURL, linkErr := e.openListClient.GetRawLink(ctx, access, task.Source.Path)
		if linkErr != nil {
			log.Printf("[download] get link failed: task=%s err=%v", task.ID, linkErr)
			if rawURL == "" {
				_, _ = e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "download", "openlist_raw_link_failed", "获取下载链接失败: "+linkErr.Error())
				return linkErr
			}
			e.taskLog(ctx, task.ID, "warn", "refresh download URL failed, fallback to task raw_url: "+linkErr.Error())
		} else {
			rawURL = refreshedURL
		}
	}
	if rawURL == "" {
		err := errors.New("download raw_url is empty")
		_, _ = e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "download", "raw_url_empty", err.Error())
		return err
	}
	downloadURL := client.ResolveMaybeRelativeURL(cfg.OpenList.BaseURL, rawURL)
	log.Printf("[download] cdn url acquired: task=%s", task.ID)
	e.taskLog(ctx, task.ID, "info", "download URL acquired from OpenList")

	localPath := toContainerPath(task.Download.LocalPath)
	return e.downloadWithResume(ctx, task, access, cfg, downloadURL, localPath)
}

func (e *DownloadExecutor) downloadWithResume(ctx context.Context, task model.Task, access client.OpenListAccess, cfg model.AppConfig, downloadURL, localPath string) error {
	maxRetries := 3
	var lastErr error
	for retry := 0; retry < maxRetries; retry++ {
		if retry > 0 {
			log.Printf("[download] retry %d/%d: task=%s", retry+1, maxRetries, task.ID)
			e.taskLog(ctx, task.ID, "warn", fmt.Sprintf("download retry %d/%d after error: %v", retry+1, maxRetries, lastErr))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(retry*retry) * time.Second):
			}
		}

		err := e.downloadOnce(ctx, task, access, cfg, downloadURL, localPath)
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, context.Canceled) {
			// A cancel only comes from a user cancel (registered task run) or
			// scheduler shutdown; in both cases the task status is managed by
			// the cancel/recovery flow — never overwrite it with a failure.
			// The download may also be marked canceled just after this runs.
			e.taskLog(context.Background(), task.ID, "info", "download stopped: "+err.Error())
			return err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			e.taskLog(context.Background(), task.ID, "error", "download aborted: "+err.Error())
			_, _ = e.taskService.MarkDownloadFailedWithDetails(context.Background(), task.ID, "download", "download_aborted", err.Error())
			return err
		}
		log.Printf("[download] failed: task=%s retry=%d err=%v", task.ID, retry+1, err)
		e.taskLog(ctx, task.ID, "warn", fmt.Sprintf("download attempt %d/%d failed: %v", retry+1, maxRetries, err))

		// Proxy URL doesn't expire - just retry with same URL
		log.Printf("[download] retrying with same proxy url: task=%s", task.ID)
	}
	message := fmt.Sprintf("下载失败：已重试%d次，最后错误：%v", maxRetries, lastErr)
	_, _ = e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "download", "download_http_error", message)
	return fmt.Errorf("download failed after %d retries: %w", maxRetries, lastErr)
}

var downloadHTTPClient = &http.Client{
	Timeout: 0,
	Transport: &http.Transport{
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
		WriteBufferSize:       256 * 1024,
		ReadBufferSize:        256 * 1024,
		ForceAttemptHTTP2:     true,
	},
}

// Segment retry policy: a failed segment is retried on its own (other segments
// keep downloading) instead of tearing the whole multi-thread download down.
// Only after the segment exhausts its attempts does the executor fall back to
// single-thread resume.
const (
	segmentMaxAttempts = 3
	segmentRetryBackoff = 2 * time.Second
)

func (e *DownloadExecutor) downloadOnce(ctx context.Context, task model.Task, access client.OpenListAccess, cfg model.AppConfig, rawURL, localPath string) error {
	threads := cfg.Worker.DownloadThreads
	if e.tuner != nil {
		if snap := e.tuner.Snapshot(); snap.Enabled && snap.DownloadThreads > threads {
			threads = snap.DownloadThreads
		}
	}
	if threads <= 1 {
		threads = 1
	}
	if info, err := os.Stat(localPath); err == nil && info.Size() > 0 && threads > 1 {
		log.Printf("[download] partial file detected, using single-thread resume: task=%s size=%s", task.ID, formatBytes(info.Size()))
		e.taskLog(ctx, task.ID, "info", "partial local file detected, switch to single-thread resume")
		threads = 1
	}
	if threads == 1 {
		return e.downloadSingle(ctx, task, access, cfg, rawURL, localPath)
	}
	return e.downloadMulti(ctx, task, access, cfg, rawURL, localPath, threads)
}

func (e *DownloadExecutor) downloadSingle(ctx context.Context, task model.Task, access client.OpenListAccess, cfg model.AppConfig, rawURL, localPath string) error {
	// Check for partial file for resume
	var offset int64
	if info, err := os.Stat(localPath); err == nil && info.Size() > 0 {
		offset = info.Size()
		log.Printf("[download] resume: task=%s offset=%d", task.ID, offset)
		e.taskLog(ctx, task.ID, "info", fmt.Sprintf("resume download from %s", formatBytes(offset)))
	}

	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return fmt.Errorf("create download dir %s: %w", filepath.Dir(localPath), err)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return err
	}
	usedOpenListAuth := applyDownloadHeaders(req, rawURL, access, cfg)
	log.Printf("[download] GET request prepared: task=%s upstream=%s openlist_auth=%t range=%t", task.ID, summarizeURL(rawURL), usedOpenListAuth, offset > 0)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	// If the source shrank, the saved offset will never be satisfiable.
	// Keep the old file intact until the upstream accepts a full GET.
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
		raw := resp.Header.Get("Content-Range")
		size, parseErr := strconv.ParseInt(strings.TrimPrefix(raw, "bytes */"), 10, 64)
		if parseErr == nil && raw == fmt.Sprintf("bytes */%d", size) && size >= 0 && size < offset {
			resp.Body.Close()
			req = req.Clone(ctx)
			req.Header.Del("Range")
			resp, err = downloadHTTPClient.Do(req)
			if err != nil {
				return fmt.Errorf("restart download: %w", err)
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				return fmt.Errorf("restart download: expected full response, got HTTP %d", resp.StatusCode)
			}
			offset = 0
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		if offset > 0 && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes */%d", offset) {
			_, err := e.taskService.MarkDownloadCompleted(ctx, task.ID, client.DownloadStatus{
				Status: "complete", TotalLength: offset, CompletedLength: offset, Files: []client.DownloadFile{{Path: localPath}},
			})
			return err
		}
		message := fmt.Sprintf("upstream returned 416 range not satisfiable; offset=%d expected=%d body=%q", offset, task.Source.FileSize, responseSnippet(resp.Body, 512))
		return errors.New(message)
	}
	if resp.StatusCode >= 400 {
		message := fmt.Sprintf("GET upstream %s returned %d %s; content_type=%q content_length=%d body=%q", summarizeURL(rawURL), resp.StatusCode, resp.Status, resp.Header.Get("Content-Type"), resp.ContentLength, responseSnippet(resp.Body, 1024))
		return errors.New(message)
	}

	// If server doesn't support Range, start over.
	var file *os.File
	if offset > 0 && resp.StatusCode == http.StatusPartialContent {
		file, err = os.OpenFile(localPath, os.O_APPEND|os.O_WRONLY, 0644)
	} else {
		if offset > 0 {
			log.Printf("[download] range ignored, restart from zero: task=%s status=%d", task.ID, resp.StatusCode)
			e.taskLog(ctx, task.ID, "warn", fmt.Sprintf("server ignored Range request (status=%d), restart download from 0", resp.StatusCode))
		}
		offset = 0
		file, err = os.Create(localPath)
	}
	if err != nil {
		return fmt.Errorf("open local file %s: %w", localPath, err)
	}
	defer file.Close()

	totalBytes := resp.ContentLength + offset
	if totalBytes < offset {
		totalBytes = task.Source.FileSize
	}
	var doneBytes int64 = offset
	buf := make([]byte, 1024*1024)
	startTime := time.Now()
	lastSSE := time.Time{}
	lastPersist := time.Time{}
	var lastMetered int64 = offset
	speedTracker := utils.NewSpeedTracker()
	speedTracker.Sample(doneBytes, startTime)

	publishDownloadProgress := func(force bool) {
		now := time.Now()
		done := doneBytes >= totalBytes && totalBytes > 0
		shouldSSE := force || done || now.Sub(lastSSE) >= time.Second
		shouldPersist := force || done || now.Sub(lastPersist) >= 3*time.Second
		if !shouldSSE && !shouldPersist {
			return
		}

		// The recorded total may understate the real file (stale scan size,
		// missing Content-Length). Once done passes it, report the truth so
		// the progress bar never shows done > total.
		displayTotal := totalBytes
		if doneBytes > displayTotal {
			displayTotal = doneBytes
		}
		progress := float64(0)
		speed := speedTracker.Sample(doneBytes, now)
		if displayTotal > 0 {
			progress = float64(doneBytes) * 100 / float64(displayTotal)
		}

		if shouldPersist {
			lastPersist = now
			log.Printf("[download] progress: task=%s %.1f%% %s/%s %s/s",
				task.ID, progress, formatBytes(doneBytes), formatBytes(displayTotal), formatBytes(speed))
			if _, syncErr := e.taskService.SyncDownloadStatus(ctx, task.ID, client.DownloadStatus{
				Status:          "active",
				TotalLength:     displayTotal,
				CompletedLength: doneBytes,
				DownloadSpeed:   speed,
			}); syncErr != nil {
				return
			}
		}

		if shouldSSE && e.eventBus != nil {
			lastSSE = now
			e.eventBus.Publish(eventbus.TaskEvent{
				TaskID: task.ID, Status: "downloading",
				DlProg: progress, DlSpeed: speed, DlDone: doneBytes, DlTotal: displayTotal,
			})
		}
		if shouldSSE && e.tuner != nil && doneBytes > lastMetered {
			e.tuner.RecordDownloadBytes(doneBytes - lastMetered)
			lastMetered = doneBytes
		}
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("write local file %s: %w", localPath, writeErr)
			}
			doneBytes += int64(n)
			publishDownloadProgress(false)
		}
		if readErr == io.EOF {
			publishDownloadProgress(true)
			break
		}
		if readErr != nil {
			return fmt.Errorf("read response body: %w", readErr)
		}
	}

	// Validate
	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("stat downloaded file %s: %w", localPath, err)
	}
	if totalBytes > 0 && info.Size() < totalBytes {
		return fmt.Errorf("downloaded file smaller than expected: expected=%s got=%s", formatBytes(totalBytes), formatBytes(info.Size()))
	}
	if task.Source.FileSize > 0 && info.Size() < task.Source.FileSize {
		return fmt.Errorf("downloaded file smaller than expected: expected=%s got=%s", formatBytes(task.Source.FileSize), formatBytes(info.Size()))
	}

	log.Printf("[download] complete: task=%s size=%s", task.ID, formatBytes(info.Size()))
	e.taskLog(ctx, task.ID, "info", "download completed: "+formatBytes(info.Size()))
	_, err = e.taskService.MarkDownloadCompleted(ctx, task.ID, client.DownloadStatus{
		Status:          "complete",
		TotalLength:     info.Size(),
		CompletedLength: info.Size(),
		Files:           []client.DownloadFile{{Path: localPath}},
	})
	return err
}

func (e *DownloadExecutor) probeDownloadSize(ctx context.Context, taskID string, access client.OpenListAccess, cfg model.AppConfig, rawURL string) (int64, error) {
	headCtx, headCancel := context.WithTimeout(ctx, 10*time.Second)
	defer headCancel()

	headReq, err := http.NewRequestWithContext(headCtx, "HEAD", rawURL, nil)
	if err != nil {
		return 0, err
	}
	usedOpenListAuth := applyDownloadHeaders(headReq, rawURL, access, cfg)
	log.Printf("[download] HEAD request prepared: task=%s upstream=%s openlist_auth=%t", taskID, summarizeURL(rawURL), usedOpenListAuth)
	headResp, err := downloadHTTPClient.Do(headReq)
	if err == nil {
		totalSize := headResp.ContentLength
		statusCode := headResp.StatusCode
		contentType := headResp.Header.Get("Content-Type")
		headResp.Body.Close()
		if statusCode < 400 && totalSize > 0 {
			return totalSize, nil
		}
		log.Printf("[download] HEAD unavailable, probing with Range GET: task=%s upstream=%s status=%d content_type=%q size=%d", taskID, summarizeURL(rawURL), statusCode, contentType, totalSize)
	} else {
		log.Printf("[download] HEAD failed, probing with Range GET: task=%s upstream=%s err=%v", taskID, summarizeURL(rawURL), err)
	}

	rangeCtx, rangeCancel := context.WithTimeout(ctx, 15*time.Second)
	defer rangeCancel()

	rangeReq, err := http.NewRequestWithContext(rangeCtx, "GET", rawURL, nil)
	if err != nil {
		return 0, err
	}
	usedOpenListAuth = applyDownloadHeaders(rangeReq, rawURL, access, cfg)
	rangeReq.Header.Set("Range", "bytes=0-0")
	log.Printf("[download] Range probe prepared: task=%s upstream=%s openlist_auth=%t", taskID, summarizeURL(rawURL), usedOpenListAuth)
	rangeResp, err := downloadHTTPClient.Do(rangeReq)
	if err != nil {
		return 0, fmt.Errorf("range probe request failed: %w", err)
	}
	defer rangeResp.Body.Close()

	if rangeResp.StatusCode == http.StatusPartialContent {
		totalSize, err := parseContentRangeTotal(rangeResp.Header.Get("Content-Range"))
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(rangeResp.Body, 1))
		log.Printf("[download] Range probe ok: task=%s size=%s", taskID, formatBytes(totalSize))
		return totalSize, nil
	}
	if rangeResp.StatusCode >= 400 {
		return 0, fmt.Errorf("range probe upstream %s returned %d %s; content_type=%q body=%q", summarizeURL(rawURL), rangeResp.StatusCode, rangeResp.Status, rangeResp.Header.Get("Content-Type"), responseSnippet(rangeResp.Body, 512))
	}
	return 0, fmt.Errorf("range probe returned %d %s, upstream does not support byte ranges", rangeResp.StatusCode, rangeResp.Status)
}

func parseContentRangeTotal(value string) (int64, error) {
	value = strings.TrimSpace(value)
	slash := strings.LastIndex(value, "/")
	if slash < 0 || slash == len(value)-1 {
		return 0, fmt.Errorf("invalid Content-Range %q", value)
	}
	totalPart := strings.TrimSpace(value[slash+1:])
	if totalPart == "*" {
		return 0, fmt.Errorf("Content-Range total size is unknown: %q", value)
	}
	total, err := strconv.ParseInt(totalPart, 10, 64)
	if err != nil || total <= 0 {
		return 0, fmt.Errorf("invalid Content-Range total size %q", value)
	}
	return total, nil
}

func (e *DownloadExecutor) downloadMulti(ctx context.Context, task model.Task, access client.OpenListAccess, cfg model.AppConfig, rawURL, localPath string, threads int) error {
	log.Printf("[download] multi-thread start: task=%s threads=%d", task.ID, threads)
	e.taskLog(ctx, task.ID, "info", fmt.Sprintf("multi-thread download started: threads=%d", threads))

	totalSize, err := e.probeDownloadSize(ctx, task.ID, access, cfg, rawURL)
	if err != nil || totalSize <= 0 || threads <= 1 {
		if err != nil {
			log.Printf("[download] size probe failed, falling back to single-thread: task=%s err=%v", task.ID, err)
			e.taskLog(ctx, task.ID, "warn", "download size probe failed, fallback to single-thread GET: "+err.Error())
		} else {
			log.Printf("[download] size unknown, falling back to single-thread: task=%s size=%d", task.ID, totalSize)
			e.taskLog(ctx, task.ID, "warn", "file size unknown, fallback to single-thread GET")
		}
		return e.downloadSingle(ctx, task, access, cfg, rawURL, localPath)
	}

	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return fmt.Errorf("create download dir %s: %w", filepath.Dir(localPath), err)
	}

	partPath := localPath + ".partmulti"
	_ = os.Remove(partPath)
	defer func() { _ = os.Remove(partPath) }()

	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("open temp file %s: %w", partPath, err)
	}
	defer file.Close()
	if err := file.Truncate(totalSize); err != nil {
		return fmt.Errorf("preallocate temp file %s: %w", partPath, err)
	}

	downloadCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	segmentSize := totalSize / int64(threads)
	type segmentResult struct {
		index int
		err   error
	}
	results := make(chan segmentResult, threads)
	var wg sync.WaitGroup
	var progressMu sync.Mutex
	var totalDone int64

	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			start := int64(idx) * segmentSize
			end := start + segmentSize - 1
			if idx == threads-1 {
				end = totalSize - 1
			}

			var segErr error
			for attempt := 1; attempt <= segmentMaxAttempts; attempt++ {
				segErr = e.downloadSegment(downloadCtx, file, access, cfg, rawURL, start, end, idx, func(n int64) {
					progressMu.Lock()
					totalDone += n
					progressMu.Unlock()
				})
				if segErr == nil {
					results <- segmentResult{index: idx}
					return
				}
				if attempt < segmentMaxAttempts {
					log.Printf("[download] segment %d attempt %d/%d failed, retrying: task=%s err=%v", idx, attempt, segmentMaxAttempts, task.ID, segErr)
					e.taskLog(downloadCtx, task.ID, "warn", fmt.Sprintf("segment %d attempt %d/%d failed, retrying: %v", idx, attempt, segmentMaxAttempts, segErr))
					select {
					case <-downloadCtx.Done():
						results <- segmentResult{index: idx, err: segErr}
						return
					case <-time.After(segmentRetryBackoff * time.Duration(attempt)):
					}
				}
			}
			results <- segmentResult{index: idx, err: segErr}
		}(i)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	startTime := time.Now()
	lastSSE := time.Time{}
	lastPersist := time.Time{}
	var lastMetered int64
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	completedSegments := 0
	var firstErr error
	speedTracker := utils.NewSpeedTracker()
	speedTracker.Sample(0, startTime)

	reportProgress := func(force bool) {
		now := time.Now()
		progressMu.Lock()
		done := totalDone
		progressMu.Unlock()
		finished := done >= totalSize && totalSize > 0
		shouldSSE := force || finished || now.Sub(lastSSE) >= time.Second
		shouldPersist := force || finished || now.Sub(lastPersist) >= 3*time.Second
		if !shouldSSE && !shouldPersist {
			return
		}

		progress := float64(done) * 100 / float64(totalSize)
		speed := speedTracker.Sample(done, now)

		if shouldPersist {
			lastPersist = now
			log.Printf("[download] progress: task=%s %.1f%% %s/%s %s/s (%d threads)",
				task.ID, progress, formatBytes(done), formatBytes(totalSize), formatBytes(speed), threads)
			if _, syncErr := e.taskService.SyncDownloadStatus(ctx, task.ID, client.DownloadStatus{
				Status: "active", TotalLength: totalSize, CompletedLength: done, DownloadSpeed: speed,
			}); syncErr != nil {
				return
			}
		}

		if shouldSSE && e.eventBus != nil {
			lastSSE = now
			e.eventBus.Publish(eventbus.TaskEvent{
				TaskID: task.ID, Status: "downloading",
				DlProg: progress, DlSpeed: speed, DlDone: done, DlTotal: totalSize,
			})
		}
		if shouldSSE && e.tuner != nil && done > lastMetered {
			e.tuner.RecordDownloadBytes(done - lastMetered)
			lastMetered = done
		}
	}

	for completedSegments < threads {
		select {
		case result, ok := <-results:
			if !ok {
				completedSegments = threads
				break
			}
			completedSegments++
			if result.err != nil && firstErr == nil {
				firstErr = result.err
				cancel()
				log.Printf("[download] segment %d failed after %d attempts, fallback to single-thread: %v", result.index, segmentMaxAttempts, result.err)
				e.taskLog(ctx, task.ID, "warn", fmt.Sprintf("multi-thread segment failed after %d attempts, fallback to single-thread: %v", segmentMaxAttempts, result.err))
			}
			reportProgress(true)
		case <-ticker.C:
			reportProgress(false)
		case <-ctx.Done():
			cancel()
			return ctx.Err()
		}
	}

	if firstErr != nil {
		_ = file.Close()
		_ = os.Remove(partPath)
		return e.downloadSingle(ctx, task, access, cfg, rawURL, localPath)
	}

	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync temp file %s: %w", partPath, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", partPath, err)
	}

	info, err := os.Stat(partPath)
	if err != nil {
		return fmt.Errorf("stat temp file %s: %w", partPath, err)
	}
	if info.Size() != totalSize {
		return fmt.Errorf("multi-thread file size mismatch: expected=%s got=%s", formatBytes(totalSize), formatBytes(info.Size()))
	}
	_ = os.Remove(localPath)
	if err := os.Rename(partPath, localPath); err != nil {
		return fmt.Errorf("move temp file to final path: %w", err)
	}

	log.Printf("[download] complete: task=%s size=%s", task.ID, formatBytes(info.Size()))
	e.taskLog(ctx, task.ID, "info", "download completed: "+formatBytes(info.Size()))
	_, err = e.taskService.MarkDownloadCompleted(ctx, task.ID, client.DownloadStatus{
		Status: "complete", TotalLength: info.Size(), CompletedLength: info.Size(),
		Files: []client.DownloadFile{{Path: localPath}},
	})
	return err
}

func (e *DownloadExecutor) downloadSegment(ctx context.Context, file *os.File, access client.OpenListAccess, cfg model.AppConfig, rawURL string, start, end int64, index int, onProgress func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return err
	}
	applyDownloadHeaders(req, rawURL, access, cfg)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("segment %d request failed: %w", index, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("segment %d upstream %s returned %d %s; body=%q", index, summarizeURL(rawURL), resp.StatusCode, resp.Status, responseSnippet(resp.Body, 512))
	}

	buf := make([]byte, 1024*1024)
	writeOffset := start
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if writeOffset+int64(n)-1 > end {
				return fmt.Errorf("segment %d exceeded expected range", index)
			}
			if _, writeErr := file.WriteAt(buf[:n], writeOffset); writeErr != nil {
				return fmt.Errorf("segment %d write failed: %w", index, writeErr)
			}
			writeOffset += int64(n)
			if onProgress != nil {
				onProgress(int64(n))
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("segment %d read failed: %w", index, readErr)
		}
	}

	expected := end - start + 1
	if writeOffset-start != expected {
		return fmt.Errorf("segment %d size mismatch: expected=%d got=%d", index, expected, writeOffset-start)
	}
	return nil
}
