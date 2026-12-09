package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"emosup/backend/internal/version"
)

// GitHubRelease mirrors the fields of the GitHub "latest release" API we need.
type GitHubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type UpgradeCheck struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	HasUpdate   bool   `json:"has_update"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
}

type UpgradeResult struct {
	Version    string `json:"version"`
	executable string
}

// UpgradeStatus is the live state of a background upgrade, exposed via
// /api/upgrade/status so the panel can show real progress and errors without
// blocking on the (potentially slow) download.
type UpgradeStatus struct {
	Running bool   `json:"running"`
	Stage   string `json:"stage"` // checking | downloading | installing | restarting
	Version string `json:"version"`
	Error   string `json:"error"`
	Success bool   `json:"success"`
}

type UpgradeService struct {
	restart    chan<- string
	statusMu   sync.Mutex
	lastStatus UpgradeStatus
	stopping   bool
	cancel     context.CancelFunc
	done       chan struct{}
}

// restart is the application's buffered handoff to its normal shutdown path.
func NewUpgradeService(restart chan<- string) *UpgradeService {
	return &UpgradeService{restart: restart}
}

// Stop cancels network I/O, but joins an installation already publishing files.
func (s *UpgradeService) Stop() {
	s.statusMu.Lock()
	s.stopping = true
	done := s.done
	if s.cancel != nil {
		s.cancel()
	}
	s.statusMu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *UpgradeService) repo() string {
	if repo := strings.TrimSpace(os.Getenv("EMOSUP_REPO")); repo != "" {
		return repo
	}
	return "binaryu/emosup"
}

// proxyPrefix mirrors the install.sh semantics: empty/"0" → no proxy,
// "1" → gh-proxy.com, otherwise treat the value as a URL prefix.
func proxyPrefix() string {
	p := strings.TrimSpace(os.Getenv("EMOSUP_PROXY"))
	switch {
	case p == "" || p == "0":
		return ""
	case p == "1":
		return "https://gh-proxy.com/"
	default:
		if strings.HasSuffix(p, "/") {
			return p
		}
		return p + "/"
	}
}

func (s *UpgradeService) githubAPIURL(path string) string {
	if prefix := proxyPrefix(); prefix != "" {
		return prefix + "https://api.github.com" + path
	}
	return "https://api.github.com" + path
}

func (s *UpgradeService) githubDownloadURL(path string) string {
	if prefix := proxyPrefix(); prefix != "" {
		return prefix + "https://github.com" + path
	}
	return "https://github.com" + path
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

// Check queries GitHub for the latest release and compares it with the running build.
func (s *UpgradeService) Check(ctx context.Context) (*UpgradeCheck, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.githubAPIURL(fmt.Sprintf("/repos/%s/releases/latest", s.repo())), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "emosup-upgrade/"+version.Version)

	resp, err := newHTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("检查更新失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("检查更新失败: GitHub 返回 %d", resp.StatusCode)
	}

	var release GitHubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&release); err != nil {
		return nil, fmt.Errorf("解析更新信息失败: %w", err)
	}

	latest := strings.TrimPrefix(strings.TrimSpace(release.TagName), "v")
	current := version.Version
	hasUpdate := latest != "" && (current == "" || current == "dev" || compareVersions(latest, current) > 0)

	return &UpgradeCheck{
		Current:     current,
		Latest:      latest,
		HasUpdate:   hasUpdate,
		Name:        release.Name,
		Body:        release.Body,
		PublishedAt: release.PublishedAt,
	}, nil
}

// compareVersions compares dot-separated numeric versions; returns <0, 0, >0.
func compareVersions(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(strings.TrimSpace(a), "v"), ".")
	pb := strings.Split(strings.TrimPrefix(strings.TrimSpace(b), "v"), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Start launches the upgrade in a background goroutine detached from the HTTP
// request context, so a slow download or a browser timeout can never abort the
// installation mid-way. Returns an error when an upgrade is already running.
func (s *UpgradeService) Start() error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.stopping || s.restart == nil {
		return errors.New("服务未就绪或正在关闭，无法升级")
	}
	if s.lastStatus.Running || s.lastStatus.Success {
		return errors.New("升级已在进行中，请稍候")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	done := make(chan struct{})
	s.cancel, s.done = cancel, done
	s.lastStatus = UpgradeStatus{Running: true, Stage: "checking"}
	go func() {
		defer close(done)
		defer cancel()
		s.runAsync(ctx)
	}()
	return nil
}

// Status returns the current upgrade state.
func (s *UpgradeService) Status() UpgradeStatus {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.lastStatus
}

func (s *UpgradeService) setStage(stage string) {
	s.statusMu.Lock()
	s.lastStatus.Stage = stage
	s.statusMu.Unlock()
}

func (s *UpgradeService) runAsync(ctx context.Context) {
	result, err := s.run(ctx)

	s.statusMu.Lock()
	s.lastStatus.Running = false
	if err != nil {
		s.lastStatus.Error = err.Error()
		s.lastStatus.Success = false
		s.statusMu.Unlock()
		log.Printf("upgrade: failed: %v", err)
		return
	}
	s.lastStatus.Success = true
	s.lastStatus.Version = result.Version
	s.statusMu.Unlock()

	log.Printf("upgrade: v%s installed, requesting graceful restart", result.Version)
	s.restart <- result.executable
}

// run downloads the release for the current platform, verifies its checksum,
// swaps program files (preserving data/ and emosup.env) and schedules a restart.
func (s *UpgradeService) run(ctx context.Context) (*UpgradeResult, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("自动升级仅支持 Linux 部署")
	}
	if isDockerContainer() {
		return nil, errors.New("Docker 部署请勿在面板内升级：请在宿主机执行 docker compose pull && docker compose up -d")
	}

	installDir, _, err := detectInstallLayout()
	if err != nil {
		return nil, err
	}

	check, err := s.Check(ctx)
	if err != nil {
		return nil, err
	}
	if !check.HasUpdate {
		return nil, fmt.Errorf("当前已是最新版本 (%s)", check.Latest)
	}

	s.statusMu.Lock()
	s.lastStatus.Stage = "downloading"
	s.lastStatus.Version = check.Latest
	s.statusMu.Unlock()
	tmpDir, err := os.MkdirTemp("", "emosup-upgrade-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	arch := runtime.GOARCH
	asset := fmt.Sprintf("emosup-linux-%s.tar.gz", arch)
	urlPath := fmt.Sprintf("/%s/releases/download/v%s/%s", s.repo(), check.Latest, asset)
	downloadURL := s.githubDownloadURL(urlPath)
	log.Printf("upgrade: downloading %s", downloadURL)

	if err := downloadFile(ctx, downloadURL, filepath.Join(tmpDir, asset), 15*time.Minute); err != nil {
		return nil, fmt.Errorf("下载升级包失败: %w", err)
	}
	if err := downloadFile(ctx, s.githubDownloadURL(urlPath+".sha256"), filepath.Join(tmpDir, asset+".sha256"), 30*time.Second); err != nil {
		return nil, fmt.Errorf("下载校验文件失败: %w", err)
	}
	if err := verifySHA256(filepath.Join(tmpDir, asset), filepath.Join(tmpDir, asset+".sha256")); err != nil {
		return nil, err
	}

	s.setStage("installing")
	extracted, err := extractTarGz(filepath.Join(tmpDir, asset), tmpDir)
	if err != nil {
		return nil, fmt.Errorf("解压升级包失败: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := swapInstall(installDir, extracted, check.Latest, s.frontendDir(installDir)); err != nil {
		return nil, err
	}

	s.setStage("restarting")
	return &UpgradeResult{Version: check.Latest, executable: filepath.Join(installDir, "emosup-server")}, nil
}

func (s *UpgradeService) frontendDir(installDir string) string {
	if env := strings.TrimSpace(os.Getenv("EMOSUP_FRONTEND_DIST")); env != "" {
		return env
	}
	return filepath.Join(installDir, "frontend")
}

func isDockerContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if os.Getenv("EMOSUP_FRONTEND_DIST") == "/app/frontend" {
		return true
	}
	return false
}

// detectInstallLayout verifies this is a release-style install and returns the
// install directory and the resolved executable path.
func detectInstallLayout() (installDir, exe string, err error) {
	exe, err = os.Executable()
	if err != nil {
		return "", "", fmt.Errorf("无法定位可执行文件: %w", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	installDir = filepath.Dir(exe)

	if !fileExists(filepath.Join(installDir, "emosup-server")) {
		return "", "", errors.New("未检测到 release 安装布局（缺少 emosup-server），仅支持 install.sh 部署的目录自动升级")
	}
	frontend := filepath.Join(installDir, "frontend")
	hasEnv := fileExists(filepath.Join(installDir, "emosup.env"))
	if !isFrontendBuildDir(frontend) && !hasEnv {
		return "", "", errors.New("未检测到 release 安装布局（缺少 frontend/ 或 emosup.env），开发环境请手动升级")
	}
	return installDir, exe, nil
}

func isFrontendBuildDir(dir string) bool {
	index, err1 := os.Stat(filepath.Join(dir, "index.html"))
	assets, err2 := os.Stat(filepath.Join(dir, "assets"))
	return err1 == nil && err2 == nil && !index.IsDir() && assets.IsDir()
}

func downloadFile(ctx context.Context, url, dest string, timeout time.Duration) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "emosup-upgrade/"+version.Version)

	resp, err := newHTTPClient(timeout).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d (%s)", resp.StatusCode, url)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

func verifySHA256(filePath, shaPath string) error {
	wantBytes, err := os.ReadFile(shaPath)
	if err != nil {
		return fmt.Errorf("读取校验文件失败: %w", err)
	}
	fields := strings.Fields(string(wantBytes))
	if len(fields) == 0 {
		return errors.New("校验文件格式错误")
	}
	want := strings.ToLower(strings.TrimSpace(fields[0]))

	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if got != want {
		return fmt.Errorf("SHA256 校验失败：got %s want %s", got, want)
	}
	return nil
}

// extractTarGz extracts into parentDir and returns the root of the extracted
// directory tree (the tarball contains a top-level emosup-linux-* folder).
func extractTarGz(archivePath, parentDir string) (string, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer gz.Close()

	root := ""
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." || strings.HasPrefix(name, ".."+string(filepath.Separator)) || filepath.IsAbs(name) {
			return "", fmt.Errorf("非法路径: %s", hdr.Name)
		}
		target := filepath.Join(parentDir, name)
		if !strings.HasPrefix(target, parentDir+string(filepath.Separator)) {
			return "", fmt.Errorf("非法路径: %s", hdr.Name)
		}
		if root == "" {
			root = filepath.Join(parentDir, strings.SplitN(name, string(filepath.Separator), 2)[0])
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return "", err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return "", err
			}
			out.Close()
		}
	}
	if root == "" {
		return "", errors.New("升级包内容为空")
	}
	return root, nil
}

// swapInstall stages all replacements first. Never rename or copy a live SQLite
// directory. Only paths owned by the release are published; an existing binary
// remains executable while it is replaced. Keep old hashed assets for open tabs.
func swapInstall(installDir, extracted, newVersion, frontendDir string) (err error) {
	srcFrontend := filepath.Join(extracted, "frontend")
	if !isFrontendBuildDir(srcFrontend) {
		return errors.New("升级包缺少完整的前端目录")
	}
	type replacement struct {
		dst, stage string
		hadOld     bool
	}
	var files []replacement
	var temporary []string
	defer func() {
		for _, dir := range temporary {
			_ = os.RemoveAll(dir)
		}
	}()
	stage := func(src, dst string, mode os.FileMode) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("升级文件无效: %s", src)
		}
		dir := filepath.Dir(dst)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(dir, ".emosup-update-")
		if err != nil {
			return err
		}
		temporary = append(temporary, tmp)
		entry := replacement{dst: dst, stage: tmp}
		if fi, err := os.Lstat(dst); err == nil {
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("安装目标不是常规文件: %s", dst)
			}
			if err := os.Link(dst, filepath.Join(tmp, "old")); err != nil {
				return err
			}
			entry.hadOld = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		out, err := os.OpenFile(filepath.Join(tmp, "new"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		files = append(files, entry)
		return nil
	}

	assets, err := os.ReadDir(filepath.Join(srcFrontend, "assets"))
	if err != nil {
		return err
	}
	if len(assets) == 0 {
		return errors.New("升级包没有前端资源")
	}
	frontends := []string{filepath.Join(installDir, "frontend")}
	if frontendDir != "" && absPath(frontendDir) != absPath(frontends[0]) {
		frontends = append(frontends, frontendDir)
	}
	for _, dst := range frontends {
		assetDir := filepath.Join(dst, "assets")
		for _, dir := range []string{dst, assetDir} {
			if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
				return fmt.Errorf("前端安装目标不是目录: %s", dir)
			}
		}
		for _, a := range assets {
			if !a.Type().IsRegular() {
				return fmt.Errorf("无效的前端资源: %s", a.Name())
			}
			if err := stage(filepath.Join(srcFrontend, "assets", a.Name()), filepath.Join(assetDir, a.Name()), 0644); err != nil {
				return err
			}
		}
		if err := stage(filepath.Join(srcFrontend, "index.html"), filepath.Join(dst, "index.html"), 0644); err != nil {
			return err
		}
	}
	for _, name := range []string{"config.example.json", "emosup.service", "install.sh", "README.txt"} {
		src := filepath.Join(extracted, name)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		mode := os.FileMode(0644)
		if name == "install.sh" {
			mode = 0755
		}
		if err := stage(src, filepath.Join(installDir, name), mode); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(extracted, "VERSION"), []byte("v"+strings.TrimPrefix(newVersion, "v")+"\n"), 0644); err != nil {
		return err
	}
	if err := stage(filepath.Join(extracted, "VERSION"), filepath.Join(installDir, "VERSION"), 0644); err != nil {
		return err
	}
	if err := stage(filepath.Join(extracted, "emosup-server"), filepath.Join(installDir, "emosup-server"), 0755); err != nil {
		return err
	}
	for i, f := range files {
		if err := os.Rename(filepath.Join(f.stage, "new"), f.dst); err != nil {
			for j := i - 1; j >= 0; j-- {
				prev := files[j]
				if prev.hadOld {
					err = errors.Join(err, os.Rename(filepath.Join(prev.stage, "old"), prev.dst))
				} else {
					err = errors.Join(err, os.Remove(prev.dst))
				}
			}
			return err
		}
	}
	return nil
}

// systemdUnit returns the systemd unit name managing this process (derived
// from the cgroup), or "" when not running under systemd.
func systemdUnit() string {
	if os.Getenv("INVOCATION_ID") == "" {
		return ""
	}
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	return parseSystemdUnitFromCgroup(string(data))
}

func parseSystemdUnitFromCgroup(cgroup string) string {
	for _, line := range strings.Split(cgroup, "\n") {
		if i := strings.LastIndex(line, "/"); i >= 0 {
			if name := strings.TrimSpace(line[i+1:]); strings.HasSuffix(name, ".service") {
				return name
			}
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
