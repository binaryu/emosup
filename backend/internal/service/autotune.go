package service

import (
	"context"
	"math"
	"sync"
	"time"

	"emosup/backend/internal/store"
	"emosup/backend/internal/utils"
)

// Auto-tune controller: adapts parallelism to measured bandwidth, AIMD-style
// (additive increase / multiplicative decrease).
//
// Tuned quantities (all applied as floors above the user-configured values
// when enabled):
//
//	DownloadConcurrency — parallel download tasks the scheduler may run
//	DownloadThreads     — per-task download threads
//	UploadConcurrency   — parallel upload tasks the scheduler may run
//	UploadParts         — per-task multipart part concurrency
//	UploadChunkMB       — multipart chunk size
//
// The tuner only measures bandwidth. Disk space is enforced by the scheduler
// using real task sizes (a download starts only while free space minus a
// headroom still covers committed + next file bytes), so tuned download
// concurrency can never fill the disk — big disks keep the full parallelism,
// small disks are tightened automatically.
const (
	tuneInterval         = 2 * time.Second
	maxDLUnits           = 16
	maxULUnits           = 10
	maxDownloadConc      = 8
	maxDownloadThreads   = 8
	gainThreshold        = 0.15
	plateauLimit         = 3
	cooldownAfterPlateau = 90 * time.Second
	cooldownAfterDrop    = 30 * time.Second
	slowStartUnits       = 4
	idleResetAfter       = 6 * time.Second
)

type TuneSnapshot struct {
	Enabled             bool `json:"enabled"`
	DownloadConcurrency int  `json:"download_concurrency"`
	DownloadThreads     int  `json:"download_threads"`
	UploadConcurrency   int  `json:"upload_concurrency"`
	UploadParts         int  `json:"upload_parts"`
	UploadChunkMB       int  `json:"upload_chunk_mb"`
}

type Tuner struct {
	mu                     sync.Mutex
	store                  *store.FileStore
	dlMeter                *utils.ThroughputMeter
	ulMeter                *utils.ThroughputMeter
	dlUnits                int
	ulUnits                int
	lastDl                 float64
	lastUl                 float64
	lastDlAt               time.Time
	lastUlAt               time.Time
	dlFeedback, ulFeedback tuneFeedback
}

type tuneFeedback struct {
	plateau  int
	cooldown time.Time
}

func NewTuner(store *store.FileStore) *Tuner {
	return &Tuner{
		store:   store,
		dlMeter: utils.NewThroughputMeter(),
		ulMeter: utils.NewThroughputMeter(),
		dlUnits: 1,
		ulUnits: 1,
	}
}

func (t *Tuner) Run(ctx context.Context) {
	now := time.Now()
	t.dlMeter.Sample(now)
	t.ulMeter.Sample(now)
	ticker := time.NewTicker(tuneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			t.tick(now)
		}
	}
}

func (t *Tuner) RecordDownloadBytes(n int64) {
	t.dlMeter.Add(n)
}

func (t *Tuner) RecordUploadBytes(n int64) {
	t.ulMeter.Add(n)
}

func (t *Tuner) enabled() bool {
	if t.store == nil {
		return false
	}
	cfg, err := t.store.LoadConfig()
	if err != nil {
		return false
	}
	// nil means "not configured yet" → enabled by default.
	return cfg.Worker.AutoTune == nil || *cfg.Worker.AutoTune
}

// Snapshot returns the current tuned floors. Callers combine them with the
// user-configured values (max) before use.
func (t *Tuner) Snapshot() TuneSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !t.enabled() {
		return TuneSnapshot{}
	}

	dl := t.dlUnits
	ul := t.ulUnits

	// Spread bandwidth across tasks and per-task threads: concurrency is the
	// number of parallel downloads, threads pick up the remainder. The
	// scheduler further gates concurrency by real free disk space.
	conc := clamp(dl, 1, maxDownloadConc)
	threads := clamp(int(math.Ceil(float64(dl)/float64(conc))), 1, maxDownloadThreads)

	return TuneSnapshot{
		Enabled:             true,
		DownloadConcurrency: conc,
		DownloadThreads:     threads,
		UploadConcurrency:   clamp(ul, 1, maxDownloadConc),
		UploadParts:         clamp(ul, 1, maxULUnits),
		UploadChunkMB:       clamp(ul*4, 4, 64),
	}
}

// tick runs the AIMD controller once. now is injected for testability.
func (t *Tuner) tick(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	dl := t.dlMeter.Sample(now)
	ul := t.ulMeter.Sample(now)

	t.dlFeedback.adjustUnits(&t.dlUnits, &t.lastDl, &t.lastDlAt, dl, now, maxDLUnits)
	t.ulFeedback.adjustUnits(&t.ulUnits, &t.lastUl, &t.lastUlAt, ul, now, maxULUnits)
}

// adjustUnits applies one AIMD step for a direction. Both the previous and the
// current window must have seen traffic (prev>0, rate>0); a zero window means
// the transfers ended or stalled, which we must not punish.
func (t *tuneFeedback) adjustUnits(units *int, last *float64, lastAt *time.Time, rate float64, now time.Time, cap int) {
	idle := lastAt.IsZero() || now.Sub(*lastAt) > idleResetAfter
	prev := *last
	if rate > 0 {
		*lastAt = now
	}
	*last = rate

	if idle || rate <= 0 || prev <= 0 {
		return
	}

	gain := (rate - prev) / prev
	if now.Before(t.cooldown) && gain > gainThreshold {
		// Cooldown only suppresses increases; drops always react.
		return
	}

	switch {
	case gain > gainThreshold:
		if *units < slowStartUnits {
			*units = minInt(*units*2, cap)
		} else {
			*units = minInt(*units+1, cap)
		}
		t.plateau = 0
	case gain < -gainThreshold:
		*units = maxInt(1, int(float64(*units)*0.7))
		t.cooldown = now.Add(cooldownAfterDrop)
		t.plateau = 0
	default:
		t.plateau++
		if t.plateau >= plateauLimit {
			t.cooldown = now.Add(cooldownAfterPlateau)
			t.plateau = 0
		}
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
