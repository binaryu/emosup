package service

import (
	"testing"
	"time"
)

func TestUploadCanGrowDuringDownloadCooldown(t *testing.T) {
	tuner := NewTuner(nil)
	now := time.Now()
	tuner.tick(now)
	for i := 1; i <= 8; i++ {
		tuner.RecordDownloadBytes(1024)
		tuner.tick(now.Add(time.Duration(i) * tuneInterval))
	}
	// Upload starts while download is cooling down.
	tuner.RecordUploadBytes(1024)
	tuner.RecordDownloadBytes(1024)
	tuner.tick(now.Add(9 * tuneInterval))
	tuner.RecordDownloadBytes(256)
	tuner.RecordUploadBytes(8192)
	tuner.tick(now.Add(10 * tuneInterval))
	if tuner.ulUnits <= 1 {
		t.Fatal("download cooldown suppressed upload growth")
	}
}
