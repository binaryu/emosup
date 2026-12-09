package service

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"emosup/backend/internal/model"
)

func remotePath(value string) string {
	return path.Clean(strings.ReplaceAll(strings.TrimSpace(value), `\`, "/"))
}

func remoteAbsolute(value string) bool {
	return path.IsAbs(value) || (len(value) >= 3 && value[1] == ':' && value[2] == '/')
}

func validateBTMapping(cfg model.QBittorrentConfig) error {
	remote, local := strings.TrimSpace(cfg.RemoteRoot), strings.TrimSpace(cfg.LocalRoot)
	if (remote == "") != (local == "") {
		return errors.New("qB 路径映射的远端前缀与本地目录必须同时填写")
	}
	if remote != "" && (!remoteAbsolute(remotePath(remote)) || !filepath.IsAbs(local)) {
		return errors.New("qB 路径映射必须使用绝对路径")
	}
	if save := strings.TrimSpace(cfg.SavePath); save != "" && !remoteAbsolute(remotePath(save)) {
		return errors.New("qB 保存目录必须是远端绝对路径，留空使用 qB 默认目录")
	}
	return nil
}

func pathInside(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(absPath(root), absPath(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// mapBTPath validates an existing path on both sides of a mapping. Symlinks
// may point within the media root, never outside it. Remote paths are not mkdir'd.
func mapBTPath(cfg model.QBittorrentConfig, mediaRoot, remote string) (string, error) {
	if err := validateBTMapping(cfg); err != nil {
		return "", err
	}
	remote = remotePath(remote)
	if !remoteAbsolute(remote) {
		return "", errors.New("qB 未返回有效的绝对下载路径")
	}
	local := filepath.FromSlash(remote)
	if strings.TrimSpace(cfg.RemoteRoot) != "" {
		prefix := remotePath(cfg.RemoteRoot)
		if remote != prefix && !strings.HasPrefix(remote, strings.TrimRight(prefix, "/")+"/") {
			return "", fmt.Errorf("qB 路径 %s 不在映射前缀 %s 下", remote, prefix)
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(remote, prefix), "/")
		local = filepath.Join(strings.TrimSpace(cfg.LocalRoot), filepath.FromSlash(rel))
	}
	if !filepath.IsAbs(local) {
		return "", errors.New("qB 路径不能直接在本机使用，请配置路径映射")
	}
	root, err := filepath.EvalSymlinks(mediaRoot)
	if err != nil {
		return "", fmt.Errorf("本地媒体根目录不可访问: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(local)
	if err != nil {
		return "", fmt.Errorf("qB 文件在本机不可访问，请检查挂载和路径映射: %w", err)
	}
	if !pathInside(root, resolved) {
		return "", errors.New("qB 映射后的路径不在本地媒体根目录内")
	}
	return absPath(resolved), nil
}

// qB owns files beneath these roots, including files without an emosup task.
// Protect both lexical and resolved paths so another local-source task cannot
// accidentally delete a seed through a different spelling of the same path.
func isBTProtectedPath(cfg model.AppConfig, mediaRoot, candidate string) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	roots := []string{filepath.Join(mediaRoot, "BT")}
	if local := strings.TrimSpace(cfg.QBittorrent.LocalRoot); local != "" {
		roots = append(roots, local)
	} else if save := strings.TrimSpace(cfg.QBittorrent.SavePath); filepath.IsAbs(save) {
		roots = append(roots, save)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		resolved = candidate
	}
	for _, root := range roots {
		if pathInside(root, candidate) {
			return true
		}
		if realRoot, err := filepath.EvalSymlinks(root); err == nil && pathInside(realRoot, resolved) {
			return true
		}
	}
	return false
}
