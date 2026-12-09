package app

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestRunReleasesStoreOnBindFailure(t *testing.T) {
	t.Setenv("EMOSUP_DATA_DIR", t.TempDir())
	app, err := New()
	if err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	app.addr = occupied.Addr().String()
	if _, err := app.Run(context.Background()); err == nil {
		t.Fatal("expected listen failure")
	}
	if err := app.store.DB().Ping(); err == nil {
		t.Fatal("store still open")
	}
}

func TestUpgradeHandoffReleasesResourcesBeforeExec(t *testing.T) {
	t.Setenv("EMOSUP_DATA_DIR", t.TempDir())
	app, err := New()
	if err != nil {
		t.Fatal(err)
	}
	app.addr = "127.0.0.1:0"
	app.restart <- "/opt/test install/emosup-server"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next, err := app.Run(ctx)
	if err != nil || next != "/opt/test install/emosup-server" {
		t.Fatalf("restart path %q: %v", next, err)
	}
	if app.scheduler.RuntimeStatus().SchedulerRunning || app.store.DB().Ping() == nil {
		t.Fatal("server still owns resources at exec handoff")
	}
	if err := app.upgrade.Start(); err == nil {
		t.Fatal("accepting upgrades during shutdown")
	}
}

func TestRunCancellationStopsWorkers(t *testing.T) {
	t.Setenv("EMOSUP_DATA_DIR", t.TempDir())
	app, err := New()
	if err != nil {
		t.Fatal(err)
	}
	app.addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := app.Run(ctx); done <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for !app.scheduler.RuntimeStatus().SchedulerRunning {
		if time.Now().After(deadline) {
			t.Fatal("scheduler did not start")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop")
	}
	if app.scheduler.RuntimeStatus().SchedulerRunning {
		t.Fatal("scheduler still running")
	}
	if err := app.store.DB().Ping(); err == nil {
		t.Fatal("store still open")
	}
}
