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
	"sync/atomic"
	"syscall"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
)

// toContainerPath rewrites legacy host download paths to the in-container path.
// Modern configs already store container paths, so this is a no-op.
func toContainerPath(path string) string {
	// Read process configuration without constructor-written shared state.
	host := strings.TrimSpace(os.Getenv("EMOSUP_DOWNLOADS_HOST"))
	container := strings.TrimSpace(os.Getenv("EMOSUP_DOWNLOADS_DIR"))
	if path == "" || host == "" || container == "" || host == container {
		return path
	}
	rel, err := filepath.Rel(host, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.Join(container, rel)
}

type DownloadExecutor struct {
	taskService    *TaskService
	openListClient client.OpenListClient
	eventBus       *eventbus.Bus
	tuner          *Tuner
}

func NewDownloadExecutor(taskService *TaskService, openListClient client.OpenListClient, eventBus *eventbus.Bus, tuner *Tuner) *DownloadExecutor {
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

func applyDownloadHeaders(req *http.Request, _ string, access client.OpenListAccess, cfg model.AppConfig) bool {
	access.BaseURL = cfg.OpenList.BaseURL
	return client.ApplyOpenListDownloadHeaders(req, access)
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
		// Incomplete — re-queue and validate the local prefix with HTTP Range.
		if _, err := e.taskService.MarkDownloadFailedWithDetails(ctx, task.ID, "recovery", "download_interrupted", "direct download interrupted during recovery; retry to restart"); err != nil {
			return false, err
		}
		if _, err := e.taskService.RetryTask(ctx, task.ID); err != nil {
			return false, err
		}
		log.Printf("recovery re-queued direct-download task: %s", task.ID)
		return true, nil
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
	CheckRedirect: client.DownloadRedirect,
	Timeout:       0,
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
	segmentMaxAttempts  = 3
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Check for partial file for resume
	var offset int64
	var validator string
	if info, err := os.Lstat(localPath); err == nil && !info.Mode().IsRegular() {
		return errors.New("download destination is not a regular file")
	} else if err == nil && info.Size() > 0 {
		validator, err = e.taskService.store.DownloadETag(ctx, task.ID)
		if err != nil {
			return err
		}
		if validator != "" {
			offset = info.Size()
		}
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
		req.Header.Set("If-Range", validator)
	}

	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", client.TransferError(err))
	}
	// If the source shrank, the saved offset will never be satisfiable.
	// Keep the old file intact until the upstream accepts a full GET.
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
		raw := resp.Header.Get("Content-Range")
		size, parseErr := strconv.ParseInt(strings.TrimPrefix(raw, "bytes */"), 10, 64)
		if parseErr == nil && raw == fmt.Sprintf("bytes */%d", size) && size >= 0 && (size < offset || (size == offset && strongETag(resp) != validator)) {
			resp.Body.Close()
			req = req.Clone(ctx)
			req.Header.Del("Range")
			req.Header.Del("If-Range")
			resp, err = downloadHTTPClient.Do(req)
			if err != nil {
				return fmt.Errorf("restart download: %w", client.TransferError(err))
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
		start, end, total, rangeErr := parseContentRange(resp.Header.Get("Content-Range"))
		// A scan size is only an estimate. Reuse a full local file only
		// after the upstream confirms that the resume offset is its EOF.
		if rangeErr == nil && start == -1 && end == -1 && offset > 0 && offset == total && validator != "" && strongETag(resp) == validator {
			_, err := e.taskService.MarkDownloadCompleted(ctx, task.ID, client.DownloadStatus{
				Status: "complete", TotalLength: total, CompletedLength: offset,
				Files: []client.DownloadFile{{Path: localPath}},
			})
			return err
		}
		return fmt.Errorf("upstream returned 416; local size=%d Content-Range=%q", offset, resp.Header.Get("Content-Range"))
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		message := fmt.Sprintf("GET upstream %s returned %d %s; content_type=%q content_length=%d body=%q", summarizeURL(rawURL), resp.StatusCode, resp.Status, resp.Header.Get("Content-Type"), resp.ContentLength, responseSnippet(resp.Body, 1024))
		return errors.New(message)
	}

	// Validate a partial response before appending anything to the file.
	// Unknown length stays unknown (0) until a clean EOF, never done/done.
	totalBytes := int64(0)
	if resp.StatusCode == http.StatusPartialContent {
		if offset == 0 || strongETag(resp) != validator {
			if err := e.taskService.store.SetDownloadETag(ctx, task, ""); err != nil {
				return err
			}
			return errors.New("partial response has no matching representation validator")
		}
		start, end, total, rangeErr := parseContentRange(resp.Header.Get("Content-Range"))
		if rangeErr != nil || start != offset || end != total-1 ||
			(resp.ContentLength >= 0 && resp.ContentLength != total-offset) {
			return fmt.Errorf("invalid resume response: offset=%d Content-Range=%q Content-Length=%d", offset, resp.Header.Get("Content-Range"), resp.ContentLength)
		}
		totalBytes = total
	} else if resp.ContentLength >= 0 {
		totalBytes = resp.ContentLength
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
	if offset == 0 {
		if err := e.taskService.store.SetDownloadETag(ctx, task, strongETag(resp)); err != nil {
			return err
		}
	}

	var received atomic.Int64
	stop := e.startDownloadProgress(ctx, task, totalBytes, func() (int64, int64) { n := received.Load(); return offset + n, n }, cancel)
	defer stop()
	buf := make([]byte, 1024*1024)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if totalBytes > 0 && int64(n) > totalBytes-offset-received.Load() {
				return errors.New("response body exceeded expected download size")
			}
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("write local file %s: %w", localPath, writeErr)
			}
			received.Add(int64(n))
		}
		if readErr == io.EOF {
			if err := stop(); err != nil {
				return err
			}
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
	if totalBytes > 0 && info.Size() != totalBytes {
		return fmt.Errorf("downloaded file size mismatch: expected=%s got=%s", formatBytes(totalBytes), formatBytes(info.Size()))
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync downloaded file %s: %w", localPath, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close downloaded file %s: %w", localPath, err)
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

func (e *DownloadExecutor) probeDownloadSize(ctx context.Context, taskID string, access client.OpenListAccess, cfg model.AppConfig, rawURL string) (int64, string, error) {
	headCtx, headCancel := context.WithTimeout(ctx, 10*time.Second)
	defer headCancel()

	headReq, err := http.NewRequestWithContext(headCtx, "HEAD", rawURL, nil)
	if err != nil {
		return 0, "", err
	}
	usedOpenListAuth := applyDownloadHeaders(headReq, rawURL, access, cfg)
	log.Printf("[download] HEAD request prepared: task=%s upstream=%s openlist_auth=%t", taskID, summarizeURL(rawURL), usedOpenListAuth)
	headResp, err := downloadHTTPClient.Do(headReq)
	if err == nil {
		totalSize := headResp.ContentLength
		statusCode := headResp.StatusCode
		contentType := headResp.Header.Get("Content-Type")
		headResp.Body.Close()
		if statusCode == http.StatusOK && totalSize > 0 {
			return totalSize, strongETag(headResp), nil
		}
		log.Printf("[download] HEAD unavailable, probing with Range GET: task=%s upstream=%s status=%d content_type=%q size=%d", taskID, summarizeURL(rawURL), statusCode, contentType, totalSize)
	} else {
		log.Printf("[download] HEAD failed, probing with Range GET: task=%s upstream=%s err=%v", taskID, summarizeURL(rawURL), err)
	}

	rangeCtx, rangeCancel := context.WithTimeout(ctx, 15*time.Second)
	defer rangeCancel()

	rangeReq, err := http.NewRequestWithContext(rangeCtx, "GET", rawURL, nil)
	if err != nil {
		return 0, "", err
	}
	usedOpenListAuth = applyDownloadHeaders(rangeReq, rawURL, access, cfg)
	rangeReq.Header.Set("Range", "bytes=0-0")
	log.Printf("[download] Range probe prepared: task=%s upstream=%s openlist_auth=%t", taskID, summarizeURL(rawURL), usedOpenListAuth)
	rangeResp, err := downloadHTTPClient.Do(rangeReq)
	if err != nil {
		return 0, "", fmt.Errorf("range probe request failed: %w", err)
	}
	defer rangeResp.Body.Close()

	if rangeResp.StatusCode == http.StatusPartialContent {
		start, end, totalSize, err := parseContentRange(rangeResp.Header.Get("Content-Range"))
		if err != nil || start != 0 || end != 0 {
			return 0, "", fmt.Errorf("invalid range probe response: %q", rangeResp.Header.Get("Content-Range"))
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(rangeResp.Body, 1))
		log.Printf("[download] Range probe ok: task=%s size=%s", taskID, formatBytes(totalSize))
		return totalSize, strongETag(rangeResp), nil
	}
	if rangeResp.StatusCode >= 400 {
		return 0, "", fmt.Errorf("range probe upstream %s returned %d %s; content_type=%q body=%q", summarizeURL(rawURL), rangeResp.StatusCode, rangeResp.Status, rangeResp.Header.Get("Content-Type"), responseSnippet(rangeResp.Body, 512))
	}
	return 0, "", fmt.Errorf("range probe returned %d %s, upstream does not support byte ranges", rangeResp.StatusCode, rangeResp.Status)
}

// Weak validators cannot prove byte-for-byte identity across requests.
func strongETag(r *http.Response) string {
	v := r.Header.Get("ETag")
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' || strings.ContainsAny(v[1:len(v)-1], "\"\r\n") {
		return ""
	}
	return v
}

// parseContentRange accepts a single byte range or the unsatisfied bytes */N
// form. Unknown totals cannot establish safe download/resume boundaries.
func parseContentRange(value string) (start, end, total int64, err error) {
	invalid := fmt.Errorf("invalid Content-Range %q", value)
	fields := strings.Fields(value)
	if len(fields) != 2 || fields[0] != "bytes" {
		return 0, 0, 0, invalid
	}
	span, size, ok := strings.Cut(fields[1], "/")
	total, err = strconv.ParseInt(size, 10, 64)
	if !ok || err != nil || total <= 0 {
		return 0, 0, 0, invalid
	}
	if span == "*" {
		return -1, -1, total, nil
	}
	first, last, ok := strings.Cut(span, "-")
	if !ok {
		return 0, 0, 0, invalid
	}
	start, err = strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, 0, invalid
	}
	end, err = strconv.ParseInt(last, 10, 64)
	if err != nil || end < start || end >= total {
		return 0, 0, 0, invalid
	}
	return start, end, total, nil
}

func (e *DownloadExecutor) downloadMulti(ctx context.Context, task model.Task, access client.OpenListAccess, cfg model.AppConfig, rawURL, localPath string, threads int) error {
	log.Printf("[download] multi-thread start: task=%s threads=%d", task.ID, threads)
	e.taskLog(ctx, task.ID, "info", fmt.Sprintf("multi-thread download started: threads=%d", threads))

	totalSize, validator, err := e.probeDownloadSize(ctx, task.ID, access, cfg, rawURL)
	if err != nil || totalSize <= 0 || validator == "" || threads <= 1 {
		if err != nil {
			log.Printf("[download] size probe failed, falling back to single-thread: task=%s err=%v", task.ID, err)
			e.taskLog(ctx, task.ID, "warn", "download size probe failed, fallback to single-thread GET: "+err.Error())
		} else {
			log.Printf("[download] size unknown, falling back to single-thread: task=%s size=%d", task.ID, totalSize)
			e.taskLog(ctx, task.ID, "warn", "size or strong ETag unavailable, using one GET")
		}
		return e.downloadSingle(ctx, task, access, cfg, rawURL, localPath)
	}

	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return fmt.Errorf("create download dir %s: %w", filepath.Dir(localPath), err)
	}

	if int64(threads) > totalSize {
		threads = int(totalSize)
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
	var totalDone, totalReceived int64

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
			var segmentDone int64
			for attempt := 1; attempt <= segmentMaxAttempts; attempt++ {
				var attemptDone int64
				segErr = e.downloadSegment(downloadCtx, file, access, cfg, rawURL, start, end, totalSize, validator, idx, func(n int64) {
					attemptDone += n
					progressMu.Lock()
					// Retried bytes consume bandwidth, but overlapping writes
					// do not create new completed bytes in this segment.
					totalReceived += n
					if attemptDone > segmentDone {
						totalDone += attemptDone - segmentDone
						segmentDone = attemptDone
					}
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

	stop := e.startDownloadProgress(ctx, task, totalSize, func() (int64, int64) { progressMu.Lock(); defer progressMu.Unlock(); return totalDone, totalReceived }, cancel)
	defer stop()
	completedSegments := 0
	var firstErr error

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
		case <-ctx.Done():
			cancel()
			wg.Wait() // Stop writers before closing/removing their file.
			return ctx.Err()
		}
	}

	if err := stop(); err != nil {
		return err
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
	if err := e.taskService.store.SetDownloadETag(ctx, task, ""); err != nil {
		return err
	}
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

func (e *DownloadExecutor) downloadSegment(ctx context.Context, file *os.File, access client.OpenListAccess, cfg model.AppConfig, rawURL string, start, end, totalSize int64, validator string, index int, onProgress func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return err
	}
	applyDownloadHeaders(req, rawURL, access, cfg)
	req.Header.Set("If-Match", validator)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("segment %d request failed: %w", index, client.TransferError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("segment %d upstream %s returned %d %s; body=%q", index, summarizeURL(rawURL), resp.StatusCode, resp.Status, responseSnippet(resp.Body, 512))
	}

	rangeStart, rangeEnd, rangeTotal, rangeErr := parseContentRange(resp.Header.Get("Content-Range"))
	if validator == "" || strongETag(resp) != validator || rangeErr != nil || rangeStart != start || rangeEnd != end || rangeTotal != totalSize ||
		(resp.ContentLength >= 0 && resp.ContentLength != end-start+1) {
		return fmt.Errorf("segment %d invalid Content-Range %q or Content-Length %d", index, resp.Header.Get("Content-Range"), resp.ContentLength)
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
