package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func sameHTTPOrigin(a, b *url.URL) bool {
	return (a.Scheme == "http" || a.Scheme == "https") && strings.EqualFold(a.Scheme, b.Scheme) && a.Host != "" && strings.EqualFold(a.Host, b.Host)
}

// OpenList credentials must not accompany the signed URL of a separate CDN.
func ApplyOpenListDownloadHeaders(req *http.Request, access OpenListAccess) bool {
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Accept", "*/*")
	base, err := url.Parse(access.BaseURL)
	if err != nil || !sameHTTPOrigin(base, req.URL) {
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
		return false
	}
	req.Header.Set("Referer", strings.TrimRight(access.BaseURL, "/")+"/")
	if access.Token != "" {
		req.Header.Set("Authorization", access.Token)
	}
	return true
}

func DownloadRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many download redirects")
	}
	// net/http may copy sensitive headers from the initial request again on
	// later hops. Once the chain leaves that origin, never restore them.
	for _, prev := range via {
		if !sameHTTPOrigin(prev.URL, req.URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Referer")
			break
		}
	}
	return nil
}

// Do not persist signed URLs from net/http errors in logs or task diagnostics.
func TransferError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

// DownloadStatus is a snapshot of a download's progress, shared by the
// download executor and the task store.
type DownloadStatus struct {
	Status          string         `json:"status"`
	TotalLength     int64          `json:"total_length"`
	CompletedLength int64          `json:"completed_length"`
	DownloadSpeed   int64          `json:"download_speed"`
	Files           []DownloadFile `json:"files"`
	ErrorMessage    string         `json:"error_message"`
}

type DownloadFile struct {
	Path string `json:"path"`
}
