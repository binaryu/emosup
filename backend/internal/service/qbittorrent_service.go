package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
	"emosup/backend/internal/store"
)

type BTTaskLink struct {
	TaskID    string           `json:"task_id"`
	FileIndex int              `json:"file_index"`
	FileName  string           `json:"file_name"`
	Status    model.TaskStatus `json:"status"`
	Progress  float64          `json:"progress"`
}

type BTTorrent struct {
	client.QBittorrentTorrent
	Tasks   []BTTaskLink `json:"tasks"`
	ScanIDs []string     `json:"scan_ids"`
}

type BTPathResult struct {
	RemotePath string `json:"remote_path"`
	LocalPath  string `json:"local_path"`
}

type QBittorrentService struct {
	store        *store.FileStore
	client       client.QBittorrentClient
	localService *LocalService
	scanService  *ScanService
	// ponytail: serialize BT scans to preserve pending edits and avoid duplicate
	// sessions; per-hash locks only if parallel scans become a real bottleneck.
	scanMu sync.Mutex
}

func NewQBittorrentService(store *store.FileStore, qbClient client.QBittorrentClient, localService *LocalService, scanService *ScanService) *QBittorrentService {
	return &QBittorrentService{store: store, client: qbClient, localService: localService, scanService: scanService}
}

func (s *QBittorrentService) buildAccess(cfg model.AppConfig) client.QBittorrentAccess {
	return client.QBittorrentAccess{BaseURL: cfg.QBittorrent.BaseURL, Username: cfg.QBittorrent.Username, Password: cfg.QBittorrent.Password}
}

func (s *QBittorrentService) TestConnection(ctx context.Context) error {
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return err
	}
	if err := validateBTMapping(cfg.QBittorrent); err != nil {
		return err
	}
	// A read verifies a cached SID too, unlike merely checking local login state.
	_, err = s.client.Torrents(ctx, s.buildAccess(cfg))
	return err
}

// Add success is independent of a later list refresh. HTTP acceptance is not
// proof that every magnet is a new torrent (qB may deduplicate it).
func (s *QBittorrentService) AddTorrents(ctx context.Context, urls []string) (int, error) {
	clean := make([]string, 0, len(urls))
	seen := make(map[string]bool)
	for _, raw := range urls {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !seen[line] {
				seen[line] = true
				clean = append(clean, line)
			}
		}
	}
	if len(clean) == 0 {
		return 0, errors.New("请输入至少一个种子链接")
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return 0, err
	}
	if err := validateBTMapping(cfg.QBittorrent); err != nil {
		return 0, err
	}
	return s.client.AddTorrents(ctx, s.buildAccess(cfg), clean, strings.TrimSpace(cfg.QBittorrent.SavePath))
}

func (s *QBittorrentService) Torrents(ctx context.Context) ([]BTTorrent, error) {
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return nil, err
	}
	torrents, err := s.client.Torrents(ctx, s.buildAccess(cfg))
	if err != nil {
		return nil, err
	}
	tasks, err := s.store.ListBTTasks()
	if err != nil {
		return nil, err
	}
	scans, err := s.store.ListBTScans()
	if err != nil {
		return nil, err
	}
	byHash := make(map[string][]BTTaskLink)
	for _, task := range tasks {
		if task.Source.BTHash != "" && task.Source.BTFileIndex != nil {
			hash := strings.ToLower(task.Source.BTHash)
			byHash[hash] = append(byHash[hash], BTTaskLink{task.ID, *task.Source.BTFileIndex, task.Source.FileName, task.Status, task.Upload.Progress})
		}
	}
	scansByHash := make(map[string][]string)
	for _, scan := range scans {
		if scan.BTHash != "" {
			hash := strings.ToLower(scan.BTHash)
			scansByHash[hash] = append(scansByHash[hash], scan.ID)
		}
	}
	result := make([]BTTorrent, 0, len(torrents))
	for _, torrent := range torrents {
		hash := strings.ToLower(torrent.Hash)
		result = append(result, BTTorrent{torrent, append([]BTTaskLink{}, byHash[hash]...), append([]string{}, scansByHash[hash]...)})
	}
	return result, nil
}

func (s *QBittorrentService) TorrentFiles(ctx context.Context, hash string) ([]client.QBittorrentFile, error) {
	hash, err := client.NormalizeQBittorrentHash(hash)
	if err != nil {
		return nil, err
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return nil, err
	}
	return s.client.TorrentFiles(ctx, s.buildAccess(cfg), hash)
}

func (s *QBittorrentService) Pause(ctx context.Context, hashes []string) error {
	return s.action(ctx, hashes, "pause")
}
func (s *QBittorrentService) Resume(ctx context.Context, hashes []string) error {
	return s.action(ctx, hashes, "resume")
}
func (s *QBittorrentService) Delete(ctx context.Context, hashes []string, deleteFiles bool) error {
	// ponytail: qB owns seed data. Destructive deletion stays in qB until it
	// can be coordinated atomically with scans, task creation and uploads.
	if deleteFiles {
		return errors.New("为保护做种和转存源文件，面板仅支持移除种子；删除数据请在 qBittorrent 中明确操作")
	}
	return s.action(ctx, hashes, "delete")
}

func (s *QBittorrentService) action(ctx context.Context, hashes []string, action string) error {
	if len(hashes) == 0 {
		return errors.New("未选择种子")
	}
	clean := make([]string, 0, len(hashes))
	for _, raw := range hashes {
		hash, err := client.NormalizeQBittorrentHash(raw)
		if err != nil {
			return err
		}
		clean = append(clean, hash)
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return err
	}
	access := s.buildAccess(cfg)
	switch action {
	case "pause":
		return s.client.Pause(ctx, access, clean)
	case "resume":
		return s.client.Resume(ctx, access, clean)
	default:
		return s.client.Delete(ctx, access, clean, false)
	}
}

func (s *QBittorrentService) torrent(ctx context.Context, cfg model.AppConfig, hash string) (client.QBittorrentTorrent, error) {
	torrents, err := s.client.Torrents(ctx, s.buildAccess(cfg))
	if err != nil {
		return client.QBittorrentTorrent{}, err
	}
	for _, torrent := range torrents {
		if strings.EqualFold(torrent.Hash, hash) {
			return torrent, nil
		}
	}
	return client.QBittorrentTorrent{}, errors.New("种子不存在，请刷新列表")
}

func (s *QBittorrentService) CheckPath(ctx context.Context, hash string) (BTPathResult, error) {
	hash, err := client.NormalizeQBittorrentHash(hash)
	if err != nil {
		return BTPathResult{}, err
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return BTPathResult{}, err
	}
	torrent, err := s.torrent(ctx, cfg, hash)
	if err != nil {
		return BTPathResult{}, err
	}
	local, err := mapBTPath(cfg.QBittorrent, s.localService.Root(), torrent.ContentPath)
	return BTPathResult{RemotePath: torrent.ContentPath, LocalPath: local}, err
}

func (s *QBittorrentService) ScanTorrent(ctx context.Context, hash string, tmdbID int64, videoType string, fileIndices ...int) (model.ScanSession, error) {
	hash, err := client.NormalizeQBittorrentHash(hash)
	if err != nil {
		return model.ScanSession{}, err
	}
	if tmdbID <= 0 || (videoType != "tv" && videoType != "movie") {
		return model.ScanSession{}, errors.New("需要有效 TMDB ID 和 tv/movie 类型")
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return model.ScanSession{}, err
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return model.ScanSession{}, err
	}
	torrent, err := s.torrent(ctx, cfg, hash)
	if err != nil {
		return model.ScanSession{}, err
	}
	if torrent.Progress < 1 || strings.HasPrefix(torrent.State, "checking") || torrent.State == "moving" || torrent.State == "error" || torrent.State == "missingFiles" {
		return model.ScanSession{}, errors.New("种子尚未完成或正在校验/移动/异常，请恢复正常后扫描")
	}
	files, err := s.client.TorrentFiles(ctx, s.buildAccess(cfg), hash)
	if err != nil {
		return model.ScanSession{}, err
	}
	selected := make(map[int]bool)
	for _, index := range fileIndices {
		if index < 0 {
			return model.ScanSession{}, errors.New("文件索引无效")
		}
		selected[index] = true
	}
	indices := make(map[int]client.QBittorrentFile)
	for _, file := range files {
		if file.Index < 0 {
			return model.ScanSession{}, errors.New("qB 文件索引无效")
		}
		if _, exists := indices[file.Index]; exists {
			return model.ScanSession{}, errors.New("qB 返回了重复文件索引")
		}
		indices[file.Index] = file
		if len(fileIndices) == 0 && file.Progress >= 1 && file.Priority > 0 && IsVideoFile(file.Name) {
			selected[file.Index] = true
		}
	}
	if len(selected) == 0 {
		return model.ScanSession{}, errors.New("没有可转存的已完成视频文件")
	}
	for index := range selected {
		file, ok := indices[index]
		if !ok || file.Progress < 1 || file.Priority <= 0 || !IsVideoFile(file.Name) {
			return model.ScanSession{}, fmt.Errorf("文件 %d 不存在、未完成、已跳过或不是视频", index)
		}
	}

	// Pending scans preserve user edits. Active/completed tasks are reused;
	// failed tasks should be retried rather than creating another upload.
	scans, err := s.store.ListBTScans()
	if err != nil {
		return model.ScanSession{}, err
	}
	covered := make(map[int]bool)
	var existing *model.ScanSession
	for _, scan := range scans {
		if scan.BTHash != hash || scan.TMDBID != tmdbID || scan.VideoType != videoType {
			continue
		}
		for _, item := range scan.Items {
			if item.BTFileIndex != nil && selected[*item.BTFileIndex] {
				covered[*item.BTFileIndex] = true
				if existing == nil {
					copy := scan
					existing = &copy
				}
			}
		}
	}
	tasks, err := s.store.ListBTTasks()
	if err != nil {
		return model.ScanSession{}, err
	}
	for _, task := range tasks {
		if task.Source.BTHash == hash && task.Source.BTFileIndex != nil && task.Target.TMDBID == tmdbID && task.Status != model.TaskStatusCanceled {
			covered[*task.Source.BTFileIndex] = true
		}
	}
	root := s.localService.Root()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return model.ScanSession{}, err
	}
	filePaths := []string{}
	btFiles := make(map[string]verifiedBTFile)
	for _, file := range files {
		if !selected[file.Index] || covered[file.Index] {
			continue
		}
		name := strings.ReplaceAll(file.Name, `\`, "/")
		if path.IsAbs(name) || strings.Contains(name, ":") || path.Clean(name) == ".." || strings.HasPrefix(path.Clean(name), "../") {
			return model.ScanSession{}, errors.New("qB 文件名超出种子保存目录")
		}
		if !remoteAbsolute(remotePath(torrent.SavePath)) {
			return model.ScanSession{}, errors.New("qB 未返回有效保存目录")
		}
		local, err := mapBTPath(cfg.QBittorrent, root, path.Join(remotePath(torrent.SavePath), name))
		if err != nil {
			return model.ScanSession{}, err
		}
		info, err := os.Stat(local)
		if err != nil {
			return model.ScanSession{}, err
		}
		if !info.Mode().IsRegular() || file.Size <= 0 || info.Size() != file.Size {
			return model.ScanSession{}, fmt.Errorf("文件 %s 的本地大小与 qB 不一致", file.Name)
		}
		rel, err := filepath.Rel(realRoot, local)
		if err != nil {
			return model.ScanSession{}, err
		}
		rel = "/" + filepath.ToSlash(rel)
		if _, exists := btFiles[rel]; exists {
			return model.ScanSession{}, errors.New("多个 qB 文件映射到同一本地文件")
		}
		filePaths = append(filePaths, rel)
		btFiles[rel] = verifiedBTFile{Index: file.Index, Size: file.Size}
	}
	if len(filePaths) == 0 {
		if existing != nil {
			return *existing, nil
		}
		return model.ScanSession{}, errors.New("所选文件已有关联转存任务，请在任务队列查看或重试")
	}
	scan, err := s.scanService.CreateScan(ctx, CreateScanRequest{
		Path: torrent.Name, FilePaths: filePaths, Source: "bt", TMDBID: tmdbID, VideoType: videoType,
		BTHash: hash, BTFiles: btFiles, BTLocalRoot: absPath(realRoot),
	})
	if err == nil {
		log.Printf("BT scan created: hash=%s scan=%s files=%d", hash, scan.ID, len(scan.Items))
	}
	return scan, err
}
