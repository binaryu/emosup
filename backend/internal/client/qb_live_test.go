package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"
)

// Opt-in only: run in a disposable qBittorrent container with --network none.
// No real tracker, peer, file, or user session is involved.
func TestDisposableQBLifecycle(t *testing.T) {
	password := os.Getenv("EMOSUP_TEST_QB_PASSWORD")
	if password == "" {
		t.Skip("requires isolated qB WebUI on container loopback")
	}
	c := NewHTTPQBittorrentClient()
	a := QBittorrentAccess{BaseURL: "http://127.0.0.1:8099", Username: "admin", Password: password}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var hashBytes [20]byte
	if _, err := rand.Read(hashBytes[:]); err != nil {
		t.Fatal(err)
	}
	hash := hex.EncodeToString(hashBytes[:])
	n, err := c.AddTorrents(ctx, a, []string{"magnet:?xt=urn:btih:" + hash + "&dn=emosup-offline-test"}, "/tmp")
	if err != nil || n != 1 {
		t.Fatalf("qB add: count=%d err=%v", n, err)
	}
	defer func() {
		if err := c.Delete(ctx, a, []string{hash}, false); err != nil {
			t.Errorf("qB remove: %v", err)
		}
	}()
	for {
		torrents, err := c.Torrents(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, torrent := range torrents {
			if torrent.Hash == hash {
				found = true
				break
			}
		}
		if found {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("qB list did not contain accepted magnet")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := c.Pause(ctx, a, []string{hash}); err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(ctx, a, []string{hash}); err != nil {
		t.Fatal(err)
	}
}
