package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

const googleDriveGranule int64 = 256 << 10

// Emos supplies an existing resumable session, not an OAuth token. Never
// send Emos credentials to storage; a 308 is a receipt, not a redirect.
func (c *HTTPEmosClient) uploadGoogleDrive(ctx context.Context, session string, file *os.File, total, chunkSize int64, onProgress func(EmosUploadProgress) error, sent func(int64)) error {
	chunkSize = max(int64(5<<20), chunkSize/googleDriveGranule*googleDriveGranule)
	report := func(n int64, restored bool) error {
		if onProgress == nil {
			return nil
		}
		return onProgress(EmosUploadProgress{UploadedBytes: n, TotalBytes: total, Restored: restored})
	}

	// The first probe may find any committed prefix. After a data PUT, a
	// recovery probe may acknowledge at most the end of that attempted PUT.
	var offset int64
	limit := total
	probe, initial := true, true
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var size int64
		contentRange := fmt.Sprintf("bytes */%d", total)
		if !probe {
			size = min(chunkSize, total-offset)
			limit = offset + size
			contentRange = fmt.Sprintf("bytes %d-%d/%d", offset, limit-1, total)
		}
		reply, err := c.putFileSection(ctx, "Google Drive upload", session, file, offset, size, contentRange, sent)
		if err == nil {
			switch reply.status {
			case http.StatusOK, http.StatusCreated:
				if limit != total || (!probe && reply.sent != size) {
					return errors.New("Google Drive returned completion before the final bytes were sent")
				}
				return report(total, initial)
			case http.StatusPermanentRedirect: // 308 Resume Incomplete
				upper := limit
				if !probe {
					upper = offset + reply.sent
				}
				next, rangeErr := driveNextOffset(reply.header, upper)
				if rangeErr != nil {
					return rangeErr
				}
				if next < offset {
					return errors.New("Google Drive acknowledged a shorter prefix during the upload")
				}
				switch {
				case next == total:
					// An inclusive Range covering the file is still not a final commit.
					err = errors.New("Google Drive has not confirmed completion")
				case initial || next > offset:
					if err := report(next, initial); err != nil {
						return err
					}
					offset, initial, probe, failures = next, false, false, 0
					continue
				case probe:
					// Same prefix after a lost response. Replay from it, but
					// don't reset the retry budget until a byte is confirmed.
					probe = false
					continue
				default:
					err = errors.New("Google Drive did not acknowledge any new bytes")
				}
			default:
				err = uploadStatusError("Google Drive upload", reply.status)
				if !retryableUploadStatus(reply.status) && reply.status != http.StatusRequestTimeout && !driveRateLimited(reply) {
					return err
				}
				// A quota error is not an expired session, even when HTTP is 403.
				err = fmt.Errorf("Google Drive upload temporarily unavailable: HTTP %d", reply.status)
			}
		}
		failures++
		if failures >= uploadRetryMaxAttempts {
			return err
		}
		if err := waitUploadRetry(ctx, failures); err != nil {
			return err
		}
		probe = true
	}
}

// A missing Range means no bytes were received. Only a single contiguous
// zero-based prefix may move the cursor; never infer receipt from bytes sent.
func driveNextOffset(header http.Header, upper int64) (int64, error) {
	values := header.Values("Range")
	if len(values) == 0 {
		return 0, nil
	}
	last, ok := strings.CutPrefix(strings.TrimSpace(values[0]), "bytes=0-")
	n, err := strconv.ParseUint(last, 10, 63)
	if len(values) != 1 || !ok || err != nil || n >= uint64(upper) {
		return 0, errors.New("invalid Google Drive upload Range")
	}
	return int64(n) + 1, nil
}

func driveRateLimited(reply uploadReply) bool {
	if reply.status != http.StatusForbidden {
		return false
	}
	var body struct {
		Error struct{ Errors []struct{ Reason string } }
	}
	if json.Unmarshal([]byte(reply.detail), &body) == nil {
		for _, e := range body.Error.Errors {
			if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
				return true
			}
		}
	}
	return false
}
