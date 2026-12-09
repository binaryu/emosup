package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func driveTestFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "demo.mkv")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The prefix can end midway through a previous request. Validate every payload
// against its claimed range, including bytes replayed after a partial receipt.
func TestGoogleDriveResumesFromRemoteAndReplaysOnlyUnconfirmedBytes(t *testing.T) {
	t.Parallel()
	const chunk = 5<<20 + googleDriveGranule
	const prefix = 43
	data := make([]byte, chunk+2*googleDriveGranule+19)
	for i := range data {
		data[i] = byte(i % 251)
	}
	total := int64(len(data))
	stored := append([]byte(nil), data[:prefix]...)
	parts := 0
	var expectedProgress = []int64{prefix}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/session" || r.Method != http.MethodPut || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Drive request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		// Never follow an HTTP redirect while interpreting a Drive 308.
		w.Header().Set("Location", "/not-an-upload")
		cr := r.Header.Get("Content-Range")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if cr == fmt.Sprintf("bytes */%d", total) {
			if parts != 0 || r.ContentLength != 0 || len(body) != 0 {
				t.Error("invalid initial probe")
			}
		} else {
			start := int64(len(stored))
			length := min(chunk, total-start)
			if cr != fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, total) || r.ContentLength != length ||
				r.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(body, data[start:start+length]) {
				t.Errorf("invalid section %q (%d bytes) at offset %d", cr, len(body), start)
				w.WriteHeader(400)
				return
			}
			parts++
			if parts == 1 {
				body = body[:googleDriveGranule+7]
			}
			stored = append(stored, body...)
			expectedProgress = append(expectedProgress, int64(len(stored)))
			if len(stored) == len(data) {
				w.WriteHeader(http.StatusCreated)
				return
			}
		}
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(stored)-1))
		w.WriteHeader(308)
	}))
	defer server.Close()
	var sent atomic.Int64
	var checkpoints []int64
	err := NewHTTPEmosClient().UploadFile(t.Context(), "google_drive", server.URL+"/session", driveTestFile(t, data),
		chunk+123, total, func(p EmosUploadProgress) error {
			if p.TotalBytes != total || p.Restored != (len(checkpoints) == 0) {
				t.Errorf("invalid checkpoint %+v", p)
			}
			checkpoints = append(checkpoints, p.UploadedBytes)
			return nil
		}, func(n int64) { sent.Add(n) })
	if err != nil || parts != 3 || !bytes.Equal(stored, data) || !reflect.DeepEqual(checkpoints, expectedProgress) || sent.Load() <= total-prefix {
		t.Fatalf("parts=%d checkpoints=%v want=%v sent=%d: %v", parts, checkpoints, expectedProgress, sent.Load(), err)
	}
}

func TestGoogleDriveQueriesAfterAmbiguousFinalPUT(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"lost response", "503", "308 covers whole file"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			var probes, puts int
			const payload = "done"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Content-Range") == "bytes */4" {
					probes++
					if puts == 0 {
						w.WriteHeader(308)
					} else {
						w.WriteHeader(200)
					}
					return
				}
				puts++
				b, err := io.ReadAll(r.Body)
				if err != nil || string(b) != payload || r.Header.Get("Content-Range") != "bytes 0-3/4" {
					t.Error("wrong data PUT")
				}
				switch tc {
				case "lost response":
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
				case "503":
					w.WriteHeader(503)
				default:
					w.Header().Set("Range", "bytes=0-3")
					w.WriteHeader(308)
				}
			}))
			defer server.Close()
			var acks []int64
			err := NewHTTPEmosClient().UploadFile(t.Context(), "google_drive", server.URL, driveTestFile(t, []byte(payload)), 1, 0, func(p EmosUploadProgress) error {
				if p.UploadedBytes == 4 && probes < 2 {
					t.Error("marked complete before final status")
				}
				acks = append(acks, p.UploadedBytes)
				return nil
			})
			if err != nil || probes != 2 || puts != 1 || !reflect.DeepEqual(acks, []int64{0, 4}) {
				t.Fatalf("probes=%d puts=%d acks=%v: %v", probes, puts, acks, err)
			}
		})
	}
}

// A quota rejection must not discard a valid session. An already committed
// file needs no data PUT, even when the local checkpoint is zero.
func TestGoogleDriveAlreadyCommittedAfterRateLimit(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 || r.Header.Get("Content-Range") != "bytes */5" {
			t.Error("expected only status probes")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"errors":[{"reason":"userRateLimitExceeded"}]}}`)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	var checkpoints []EmosUploadProgress
	err := NewHTTPEmosClient().UploadFile(t.Context(), "google_drive", server.URL, driveTestFile(t, []byte("video")), 1, 0, func(ack EmosUploadProgress) error {
		checkpoints = append(checkpoints, ack)
		return nil
	}, func(int64) { t.Error("already uploaded bytes counted as sent") })
	if err != nil || calls.Load() != 2 || !reflect.DeepEqual(checkpoints, []EmosUploadProgress{{Restored: true, UploadedBytes: 5, TotalBytes: 5}}) {
		t.Fatalf("checkpoints=%v: %v", checkpoints, err)
	}
}

func TestGoogleDriveRejectsWrongTokenType(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"type":"onedrive","file_id":"other","data":{"upload_url":"https://storage.invalid/other"}}`)
	}))
	defer server.Close()
	_, err := NewHTTPEmosClient().GetUploadToken(t.Context(), EmosAccess{BaseURL: server.URL, Token: "test"}, EmosUploadTokenRequest{FileStorage: "google_drive"})
	if err == nil {
		t.Fatal("explicit Google Drive selection silently used a different protocol")
	}
}

func TestGoogleDriveDoesNotAcceptInvalidReceipts(t *testing.T) {
	t.Parallel()
	file := driveTestFile(t, make([]byte, (5<<20)+1))
	for _, tc := range []struct {
		name    string
		probe   bool
		status  int
		receipt string
		expired bool
	}{
		{"nonzero start", true, 308, "bytes=4-10", false},
		{"malformed", true, 308, "bytes=0-oops", false},
		{"overflow", true, 308, "bytes=0-9223372036854775808", false},
		{"beyond file", true, 308, "bytes=0-5242881", false},
		{"beyond sent chunk", false, 308, "bytes=0-5242880", false},
		{"early completion", false, 200, "", false},
		{"unexpected accepted", false, 202, "", false},
		{"expired on probe", true, 404, "", true},
		{"expired during upload", false, 410, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tc.probe && r.ContentLength == 0 {
					w.WriteHeader(308)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.receipt != "" {
					w.Header().Set("Range", tc.receipt)
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			err := NewHTTPEmosClient().UploadFile(t.Context(), "google_drive", server.URL+"?session=secret", file, 1, 0, func(p EmosUploadProgress) error {
				if p.UploadedBytes != 0 {
					t.Errorf("credited invalid receipt: %+v", p)
				}
				return nil
			})
			if err == nil || errors.Is(err, ErrUploadSessionExpired) != tc.expired || strings.Contains(err.Error(), "session=secret") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestGoogleDriveBoundedRetryAndCancellation(t *testing.T) {
	t.Parallel()
	for _, cancelOnData := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancelOnData), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ContentLength > 0 {
					_, _ = io.Copy(io.Discard, r.Body)
					puts.Add(1)
					if cancelOnData {
						cancel()
					}
				}
				// No Range: no bytes acknowledged, not even on a data PUT.
				w.WriteHeader(308)
			}))
			defer server.Close()
			err := NewHTTPEmosClient().UploadFile(ctx, "google_drive", server.URL, driveTestFile(t, []byte("video")), 1, 0, nil)
			want := int32(uploadRetryMaxAttempts)
			if cancelOnData {
				want = 1
			}
			if err == nil || errors.Is(err, context.Canceled) != cancelOnData || puts.Load() != want {
				t.Fatalf("puts=%d: %v", puts.Load(), err)
			}
		})
	}
}
