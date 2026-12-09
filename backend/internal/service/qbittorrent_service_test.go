package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
	"emosup/backend/internal/store"
)

type stubQBClient struct {
	mu                    sync.Mutex
	torrent               client.QBittorrentTorrent
	files                 []client.QBittorrentFile
	readErr               error
	addCalls, deleteCalls int
	savePath              string
	deletedFiles          bool
}

func (c *stubQBClient) Login(context.Context, client.QBittorrentAccess) error { return nil }
func (c *stubQBClient) AddTorrents(_ context.Context, _ client.QBittorrentAccess, urls []string, save string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addCalls++
	c.savePath = save
	return len(urls), nil
}
func (c *stubQBClient) Torrents(context.Context, client.QBittorrentAccess) ([]client.QBittorrentTorrent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []client.QBittorrentTorrent{c.torrent}, c.readErr
}
func (c *stubQBClient) TorrentFiles(context.Context, client.QBittorrentAccess, string) ([]client.QBittorrentFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]client.QBittorrentFile{}, c.files...), c.readErr
}
func (c *stubQBClient) Pause(context.Context, client.QBittorrentAccess, []string) error  { return nil }
func (c *stubQBClient) Resume(context.Context, client.QBittorrentAccess, []string) error { return nil }
func (c *stubQBClient) Delete(_ context.Context, _ client.QBittorrentAccess, _ []string, files bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleteCalls++
	c.deletedFiles = files
	return nil
}

type btFixture struct {
	q          *QBittorrentService
	tasks      *TaskService
	store      *store.FileStore
	client     *stubQBClient
	root, hash string
	trees      *atomic.Int32
}

func newBTFixture(t *testing.T) btFixture {
	t.Helper()
	fs := newTaskTestStore(t)
	t.Cleanup(func() { _ = fs.Close() })
	root := filepath.Join(fs.Root(), "media")
	seedRoot := filepath.Join(root, "seeds")
	if err := os.MkdirAll(filepath.Join(seedRoot, "Show"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"S01E01.mkv": 1024, "S01E02.mkv": 2048, "S01E03.mkv": 4, "S01E99.mkv": 16, "notes.nfo": 5} {
		if err := os.WriteFile(filepath.Join(seedRoot, "Show", name), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	trees := &atomic.Int32{}
	emos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trees.Add(1)
		_ = json.NewEncoder(w).Encode(client.EmosVideoTree{VideoType: "tv", ItemType: "vl", ItemID: 10, TMDBID: 123, Title: "Show", Seasons: []client.EmosSeason{{SeasonNumber: 1, Episodes: []client.EmosEpisode{{ItemType: "ve", ItemID: 101, EpisodeNumber: 1}, {ItemType: "ve", ItemID: 102, EpisodeNumber: 2}}}}})
	}))
	t.Cleanup(emos.Close)
	cfg, err := fs.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Local.Root = root
	cfg.QBittorrent = model.QBittorrentConfig{BaseURL: "http://qb.example", Username: "test", Password: "test", SavePath: "/remote/downloads", RemoteRoot: "/remote/downloads", LocalRoot: seedRoot}
	cfg.Emos.BaseURL, cfg.Emos.Token = emos.URL, "test-token"
	if err := fs.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	qb := &stubQBClient{torrent: client.QBittorrentTorrent{Hash: hash, Name: "Show", State: "uploading", Progress: 1, SavePath: "/remote/downloads", ContentPath: "/remote/downloads/Show"}, files: []client.QBittorrentFile{
		{Index: 0, Name: "Show/S01E01.mkv", Size: 1024, Progress: 1, Priority: 1},
		{Index: 1, Name: "Show/S01E02.mkv", Size: 2048, Progress: 1, Priority: 1},
		{Index: 2, Name: "Show/notes.nfo", Size: 5, Progress: 1, Priority: 1},
		{Index: 3, Name: "Show/S01E03.mkv", Size: 4096, Progress: 0.1, Priority: 0},
	}}
	local := NewLocalService(fs)
	scan := NewScanService(fs, nil, local, NewEmosService(fs, client.NewHTTPEmosClient()), NewMatchService())
	return btFixture{NewQBittorrentService(fs, qb, local, scan), NewTaskService(fs), fs, qb, root, hash, trees}
}

func TestBTScanTaskUploadAndRetention(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	ctx := context.Background()
	scan, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv")
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Items) != 2 || scan.BTHash != f.hash || scan.Items[0].BTFileIndex == nil || *scan.Items[0].BTFileIndex != 0 {
		t.Fatalf("bad scan association: %+v", scan)
	}
	for _, item := range scan.Items {
		if !filepath.IsAbs(item.OpenListPath) {
			t.Fatal("BT scan must snapshot verified absolute paths")
		}
	}
	// Changing the browse root cannot redirect this already-verified scan.
	cfg, _ := f.store.LoadConfig()
	cfg.Local.Root = t.TempDir()
	if err := f.store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	keep := false
	result, err := f.tasks.BatchCreateTasks(ctx, BatchCreateTasksRequest{ScanSessionID: scan.ID, ItemIDs: []string{scan.Items[0].ID, scan.Items[1].ID}, KeepLocalFile: &keep})
	if err != nil || len(result.Created) != 2 {
		t.Fatalf("create: %+v %v", result, err)
	}
	task, err := f.tasks.GetTask(ctx, result.Created[0].TaskID)
	if err != nil || !task.KeepLocalFile || task.Source.BTHash != f.hash || task.Source.BTFileIndex == nil || *task.Source.BTFileIndex != 0 || task.Download.LocalPath != scan.Items[0].OpenListPath {
		t.Fatalf("task lost BT source: %+v %v", task, err)
	}
	// Even a legacy/incorrect keep flag must not delete BT data on completion.
	if _, err := f.store.UpdateTask(task.ID, func(task *model.Task) error { task.KeepLocalFile = false; return nil }); err != nil {
		t.Fatal(err)
	}
	uploader := &stubEmosUploadClient{tokenResult: client.EmosUploadTokenResult{FileID: "file", UploadURL: "https://upload.example/session", UploadType: "onedrive"}, uploadProgress: []client.EmosUploadProgress{{UploadedBytes: 1024, TotalBytes: 1024}}}
	if err := NewUploadExecutor(f.tasks, uploader, nil, nil).Execute(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(task.Download.LocalPath); err != nil {
		t.Fatal("upload deleted seed data", err)
	}
	list, err := f.q.Torrents(ctx)
	if err != nil || len(list) != 1 || len(list[0].Tasks) != 2 || len(list[0].ScanIDs) != 0 {
		t.Fatalf("missing associations: %+v %v", list, err)
	}
	// Restore the root for another scan; completed and pending tasks both deduplicate.
	cfg.Local.Root = f.root
	_ = f.store.SaveConfig(cfg)
	if _, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv"); err == nil {
		t.Fatal("repeated scan should point at existing tasks")
	}
	retried, err := f.tasks.RetryTask(ctx, task.ID)
	if err != nil || retried.Status != model.TaskStatusUploadPending || retried.Upload.FileID != "" || retried.Upload.UploadedBytes != 0 {
		t.Fatalf("completed BT retry must upload the retained file with a fresh context: %+v %v", retried, err)
	}
	if err := f.tasks.DeleteTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(task.Download.LocalPath); err != nil {
		t.Fatal("task deletion removed seed data", err)
	}
}

func TestBTRetryCannotDuplicateReplacementOrDownloadMissingLocalFile(t *testing.T) {
	f := newBTFixture(t)
	ctx := context.Background()
	create := func() model.Task {
		scan, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv", 0)
		if err != nil {
			t.Fatal(err)
		}
		result, err := f.tasks.BatchCreateTasks(ctx, BatchCreateTasksRequest{ScanSessionID: scan.ID, ItemIDs: []string{scan.Items[0].ID}})
		if err != nil || len(result.Created) != 1 {
			t.Fatalf("create: %+v %v", result, err)
		}
		task, err := f.tasks.GetTask(ctx, result.Created[0].TaskID)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	first := create()
	if _, err := f.tasks.CancelTask(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second := create()
	if _, err := f.tasks.RetryTask(ctx, first.ID); err == nil {
		t.Fatal("retry duplicated another active BT task")
	}
	first, _ = f.tasks.GetTask(ctx, first.ID)
	if first.Status != model.TaskStatusCanceled {
		t.Fatal("conflicting retry changed the old task")
	}
	if _, err := f.store.UpdateTask(second.ID, func(task *model.Task) error { task.Status = model.TaskStatusCompleted; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(second.Download.LocalPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.RetryTask(ctx, second.ID); err == nil {
		t.Fatal("missing BT file was queued as an OpenList download")
	}
}

func TestBTRepeatedScanPreservesEditsAndAllowsNewSelection(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	ctx := context.Background()
	first, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.store.UpdateScanItem(first.ID, first.Items[0].ID, func(item *model.ScanItem) error { item.SelectedTitle = "user edit"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			again, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv", 0)
			if err != nil || again.ID != first.ID || again.Items[0].SelectedTitle != "user edit" {
				t.Errorf("duplicate scan lost edit: %+v %v", again, err)
			}
		}()
	}
	wg.Wait()
	if f.trees.Load() != 1 {
		t.Fatalf("repeat fetched media tree %d times", f.trees.Load())
	}
	second, err := f.q.ScanTorrent(ctx, f.hash, 123, "tv", 1)
	if err != nil || second.ID == first.ID || len(second.Items) != 1 || *second.Items[0].BTFileIndex != 1 {
		t.Fatalf("new selection: %+v %v", second, err)
	}
}

func TestBTRejectsUnsafeOrIncompleteSelections(t *testing.T) {
	for _, name := range []string{"incomplete torrent", "checking", "missing", "unselected", "nonvideo", "missing index", "wrong size", "traversal", "symlink", "bad hash"} {
		t.Run(name, func(t *testing.T) {
			f := newBTFixture(t)
			hash := f.hash
			index := 0
			switch name {
			case "incomplete torrent":
				f.client.torrent.Progress = .5
			case "checking":
				f.client.torrent.State = "checkingUP"
			case "missing":
				f.client.torrent.State = "missingFiles"
			case "unselected":
				index = 3
			case "nonvideo":
				index = 2
			case "missing index":
				index = 99
			case "wrong size":
				f.client.files[0].Size++
			case "traversal":
				f.client.files[0].Name = "../S01E01.mkv"
			case "symlink":
				outside := filepath.Join(t.TempDir(), "S01E01.mkv")
				_ = os.WriteFile(outside, make([]byte, 1024), 0600)
				link := filepath.Join(f.root, "seeds", "Show", "S01E01.mkv")
				_ = os.Remove(link)
				if err := os.Symlink(outside, link); err != nil {
					t.Fatal(err)
				}
			case "bad hash":
				hash = "all"
			}
			if _, err := f.q.ScanTorrent(context.Background(), hash, 123, "tv", index); err == nil {
				t.Fatal("unsafe scan was accepted")
			}
			scans, err := f.store.ListScans()
			if err != nil || len(scans) != 0 {
				t.Fatalf("invalid scan persisted: %+v %v", scans, err)
			}
		})
	}
}

func TestBTAddAcknowledgementAndDeletePolicy(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	ctx := context.Background()
	f.client.readErr = errors.New("list unavailable")
	count, err := f.q.AddTorrents(ctx, []string{"magnet:?one", "magnet:?one", "magnet:?two"})
	if err != nil || count != 2 || f.client.addCalls != 1 || f.client.savePath != "/remote/downloads" {
		t.Fatalf("add incorrectly depends on list: %d %v", count, err)
	}
	if err := f.q.TestConnection(ctx); err == nil {
		t.Fatal("connection test must check the upstream, not cached login")
	}
	if err := f.q.Delete(ctx, []string{f.hash}, true); err == nil || f.client.deleteCalls != 0 {
		t.Fatal("physical deletion reached qB")
	}
	if err := f.q.Delete(ctx, []string{"all"}, false); err == nil {
		t.Fatal("all sentinel accepted")
	}
	if err := f.q.Delete(ctx, []string{f.hash}, false); err != nil || f.client.deleteCalls != 1 || f.client.deletedFiles {
		t.Fatalf("torrent-only delete: %v", err)
	}
}

func TestBTPathMappingAndGenericScanGuard(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	ctx := context.Background()
	result, err := f.q.CheckPath(ctx, f.hash)
	if err != nil || result.LocalPath != filepath.Join(f.root, "seeds", "Show") {
		t.Fatalf("mapped path: %+v %v", result, err)
	}
	cfg, _ := f.store.LoadConfig()
	if _, err := mapBTPath(cfg.QBittorrent, f.root, "/remote/downloads-other/Show"); err == nil {
		t.Fatal("prefix sibling accepted")
	}
	cfg.QBittorrent.RemoteRoot = "C:/downloads"
	if got, err := mapBTPath(cfg.QBittorrent, f.root, `C:\downloads\Show`); err != nil || got != result.LocalPath {
		t.Fatalf("windows mapping: %s %v", got, err)
	}
	cfg.QBittorrent.LocalRoot = ""
	if err := validateBTMapping(cfg.QBittorrent); err == nil {
		t.Fatal("half mapping accepted")
	}
	if _, err := f.q.scanService.CreateScan(ctx, CreateScanRequest{Source: "bt", Path: "/seeds", TMDBID: 123, VideoType: "tv"}); err == nil {
		t.Fatal("unverified generic BT scan accepted")
	}
	if _, err := f.q.scanService.CreateScan(ctx, CreateScanRequest{
		Source: "bt", FilePaths: []string{"/seeds/Show/S01E01.mkv"}, TMDBID: 123, VideoType: "tv", BTHash: f.hash, BTLocalRoot: f.root,
		BTFiles: map[string]verifiedBTFile{"/seeds/Show/S01E01.mkv": {Index: 0, Size: 1025}},
	}); err == nil {
		t.Fatal("scan ignored the qB-verified size snapshot")
	}
}
