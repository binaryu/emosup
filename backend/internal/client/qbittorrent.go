package client

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type QBittorrentAccess struct {
	BaseURL  string
	Username string
	Password string
}

type QBittorrentTorrent struct {
	Hash         string  `json:"hash"`
	Name         string  `json:"name"`
	State        string  `json:"state"`
	Progress     float64 `json:"progress"`
	Size         int64   `json:"size"`
	Downloaded   int64   `json:"downloaded"`
	Uploaded     int64   `json:"uploaded"`
	Ratio        float64 `json:"ratio"`
	SavePath     string  `json:"save_path"`
	ContentPath  string  `json:"content_path"`
	Category     string  `json:"category"`
	AddedOn      int64   `json:"added_on"`
	CompletionOn int64   `json:"completion_on"`
	DLSpeed      int64   `json:"dlspeed"`
	UPSpeed      int64   `json:"upspeed"`
}

type QBittorrentFile struct {
	Index      int     `json:"index"`
	Name       string  `json:"name"`
	Size       int64   `json:"size"`
	Progress   float64 `json:"progress"`
	Priority   int     `json:"priority"`
	IsSeed     bool    `json:"is_seed"`
	PieceRange []int   `json:"piece_range"`
}

type QBittorrentClient interface {
	Login(ctx context.Context, access QBittorrentAccess) error
	AddTorrents(ctx context.Context, access QBittorrentAccess, urls []string, savePath string) (int, error)
	Torrents(ctx context.Context, access QBittorrentAccess) ([]QBittorrentTorrent, error)
	TorrentFiles(ctx context.Context, access QBittorrentAccess, hash string) ([]QBittorrentFile, error)
	Pause(ctx context.Context, access QBittorrentAccess, hashes []string) error
	Resume(ctx context.Context, access QBittorrentAccess, hashes []string) error
	Delete(ctx context.Context, access QBittorrentAccess, hashes []string, deleteFiles bool) error
}

type HTTPQBittorrentClient struct {
	// ponytail: serialize operations for one configured qB account; use a
	// separate session lock only if concurrent API traffic becomes a bottleneck.
	mu         sync.Mutex
	httpClient *http.Client
	access     QBittorrentAccess
	loggedIn   bool
}

func NewHTTPQBittorrentClient() *HTTPQBittorrentClient {
	jar, _ := cookiejar.New(nil)
	return &HTTPQBittorrentClient{httpClient: &http.Client{
		Timeout: 30 * time.Second, Jar: jar,
		// Never forward a login body or SID to a redirect target.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *HTTPQBittorrentClient) base(access QBittorrentAccess) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(access.BaseURL), "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(base, "#") {
		return "", errors.New("qbittorrent base_url must be an absolute HTTP(S) URL without credentials, query or fragment")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("qbittorrent base_url has an invalid port")
		}
	}
	if strings.TrimSpace(access.Username) == "" || strings.TrimSpace(access.Password) == "" {
		return "", errors.New("qbittorrent username and password are required")
	}
	return base, nil
}

// All helpers below that touch session state are called with mu held.
func (c *HTTPQBittorrentClient) prepare(ctx context.Context, access QBittorrentAccess) error {
	base, err := c.base(access)
	if err != nil {
		return err
	}
	if c.access != access {
		c.access = access
		c.loggedIn = false
		c.httpClient.Jar, _ = cookiejar.New(nil)
	}
	if !c.loggedIn {
		return c.login(ctx, base)
	}
	return nil
}

// Do not include server bodies, URLs or transport errors in errors: they may
// echo credentials. Preserve context cancellation without exposing secrets.
func (c *HTTPQBittorrentClient) send(ctx context.Context, base, method, endpoint, contentType string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/v2/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, errors.New("qbittorrent invalid request")
	}
	req.Header.Set("Referer", base+"/")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, errors.New("qbittorrent request failed (transport error)")
	}
	defer resp.Body.Close()
	// Status alone is sufficient for authentication failures, even if the body fails.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, errors.New("qbittorrent response read failed")
	}
	return data, resp.StatusCode, nil
}

func (c *HTTPQBittorrentClient) login(ctx context.Context, base string) error {
	c.loggedIn = false
	c.httpClient.Jar, _ = cookiejar.New(nil)
	form := url.Values{"username": {c.access.Username}, "password": {c.access.Password}}
	body, status, err := c.send(ctx, base, http.MethodPost, "auth/login", "application/x-www-form-urlencoded", []byte(form.Encode()))
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("qbittorrent login failed: http %d", status)
	}
	if status != http.StatusNoContent && !strings.EqualFold(strings.TrimSpace(string(body)), "Ok.") {
		return errors.New("qbittorrent login rejected")
	}
	u, _ := url.Parse(base + "/api/v2/")
	for _, cookie := range c.httpClient.Jar.Cookies(u) {
		if (cookie.Name == "SID" || strings.HasPrefix(cookie.Name, "QBT_SID_")) && cookie.Value != "" {
			c.loggedIn = true
			return nil
		}
	}
	return errors.New("qbittorrent login returned no SID")
}

func (c *HTTPQBittorrentClient) Login(ctx context.Context, access QBittorrentAccess) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prepare(ctx, access)
}

func (c *HTTPQBittorrentClient) request(ctx context.Context, method, endpoint, contentType string, body []byte, retried *bool) ([]byte, error) {
	base, _ := c.base(c.access)
	for {
		data, status, err := c.send(ctx, base, method, endpoint, contentType, body)
		if err != nil {
			return nil, err
		} // Never retry ambiguous network/write failures.
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			c.loggedIn = false
			if !*retried {
				*retried = true
				if err := c.login(ctx, base); err != nil {
					return nil, err
				}
				continue
			}
		}
		asyncAdd := endpoint == "torrents/add" && status == http.StatusAccepted
		emptyAction := method == http.MethodPost && endpoint != "torrents/add" && status == http.StatusNoContent
		if status != http.StatusOK && !asyncAdd && !emptyAction {
			return nil, fmt.Errorf("qbittorrent request failed: http %d", status)
		}
		return data, nil
	}
}

func (c *HTTPQBittorrentClient) run(ctx context.Context, access QBittorrentAccess, method, endpoint, contentType string, body []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.prepare(ctx, access); err != nil {
		return nil, err
	}
	retried := false
	if endpoint == "torrents/pause" || endpoint == "torrents/resume" {
		// Control actions are infrequent. Re-read the version so an external
		// qB upgrade cannot leave this process permanently using old endpoints.
		version, err := c.request(ctx, http.MethodGet, "app/version", "", nil, &retried)
		if err != nil {
			return nil, err
		}
		major, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")
		n, err := strconv.Atoi(major)
		if !ok || err != nil || (n != 4 && n != 5) {
			return nil, errors.New("qbittorrent unsupported application version")
		}
		if n == 5 {
			if endpoint == "torrents/pause" {
				endpoint = "torrents/stop"
			} else {
				endpoint = "torrents/start"
			}
		}
	}
	return c.request(ctx, method, endpoint, contentType, body, &retried)
}

func (c *HTTPQBittorrentClient) AddTorrents(ctx context.Context, access QBittorrentAccess, urls []string, savePath string) (int, error) {
	cleaned := make([]string, 0, len(urls))
	for _, raw := range urls {
		if raw = strings.TrimSpace(raw); raw != "" {
			cleaned = append(cleaned, raw)
		}
	}
	if len(cleaned) == 0 {
		return 0, errors.New("qbittorrent torrent URLs are required")
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("urls", strings.Join(cleaned, "\n")); err != nil {
		return 0, err
	}
	if strings.TrimSpace(savePath) != "" {
		if err := writer.WriteField("savepath", savePath); err != nil {
			return 0, err
		}
	}
	if err := writer.Close(); err != nil {
		return 0, err
	}
	data, err := c.run(ctx, access, http.MethodPost, "torrents/add", writer.FormDataContentType(), body.Bytes())
	if err != nil {
		return 0, err
	}
	if strings.EqualFold(strings.TrimSpace(string(data)), "Ok.") {
		return len(cleaned), nil // Legacy qB replies without per-link counts.
	}
	var result struct {
		Success *int `json:"success_count"`
		Pending *int `json:"pending_count"`
		Failed  *int `json:"failure_count"`
	}
	if json.Unmarshal(data, &result) == nil && result.Success != nil && result.Pending != nil && result.Failed != nil {
		n := len(cleaned)
		if *result.Success >= 0 && *result.Success <= n && *result.Pending >= 0 && *result.Pending <= n-*result.Success &&
			*result.Failed == n-*result.Success-*result.Pending && *result.Failed < n {
			return n - *result.Failed, nil
		}
	}
	return 0, errors.New("qbittorrent did not confirm torrent submission")
}

func (c *HTTPQBittorrentClient) Torrents(ctx context.Context, access QBittorrentAccess) ([]QBittorrentTorrent, error) {
	data, err := c.run(ctx, access, http.MethodGet, "torrents/info", "", nil)
	if err != nil {
		return nil, err
	}
	var torrents []QBittorrentTorrent
	if json.Unmarshal(data, &torrents) != nil {
		return nil, errors.New("qbittorrent invalid torrent response")
	}
	return torrents, nil
}

// NormalizeQBittorrentHash validates one hash at service/API boundaries.
func NormalizeQBittorrentHash(hash string) (string, error) {
	return qbHashes([]string{strings.TrimSpace(hash)})
}

func qbHashes(hashes []string) (string, error) {
	if len(hashes) == 0 {
		return "", errors.New("qbittorrent hashes are required")
	}
	seen := make(map[string]bool, len(hashes))
	result := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if len(hash) != 40 && len(hash) != 64 {
			return "", errors.New("qbittorrent invalid hash: expected 40 or 64 hexadecimal characters")
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return "", errors.New("qbittorrent invalid hexadecimal hash")
		}
		hash = strings.ToLower(hash)
		if !seen[hash] {
			seen[hash] = true
			result = append(result, hash)
		}
	}
	return strings.Join(result, "|"), nil
}

func (c *HTTPQBittorrentClient) TorrentFiles(ctx context.Context, access QBittorrentAccess, hash string) ([]QBittorrentFile, error) {
	hash, err := qbHashes([]string{hash})
	if err != nil {
		return nil, err
	}
	data, err := c.run(ctx, access, http.MethodGet, "torrents/files?"+url.Values{"hash": {hash}}.Encode(), "", nil)
	if err != nil {
		return nil, err
	}
	var files []QBittorrentFile
	if json.Unmarshal(data, &files) != nil {
		return nil, errors.New("qbittorrent invalid file response")
	}
	return files, nil
}

func (c *HTTPQBittorrentClient) Pause(ctx context.Context, access QBittorrentAccess, hashes []string) error {
	return c.torrentsAction(ctx, access, "pause", hashes, nil)
}
func (c *HTTPQBittorrentClient) Resume(ctx context.Context, access QBittorrentAccess, hashes []string) error {
	return c.torrentsAction(ctx, access, "resume", hashes, nil)
}
func (c *HTTPQBittorrentClient) Delete(ctx context.Context, access QBittorrentAccess, hashes []string, deleteFiles bool) error {
	return c.torrentsAction(ctx, access, "delete", hashes, url.Values{"deleteFiles": {strconv.FormatBool(deleteFiles)}})
}
func (c *HTTPQBittorrentClient) torrentsAction(ctx context.Context, access QBittorrentAccess, action string, hashes []string, form url.Values) error {
	joined, err := qbHashes(hashes)
	if err != nil {
		return err
	}
	if form == nil {
		form = url.Values{}
	}
	form.Set("hashes", joined)
	_, err = c.run(ctx, access, http.MethodPost, "torrents/"+action, "application/x-www-form-urlencoded", []byte(form.Encode()))
	return err
}
