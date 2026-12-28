package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadinessTrackerNoServers(t *testing.T) {
	readyFile := filepath.Join(t.TempDir(), "sriovdp-ready")
	rt := newReadinessTracker(readyFile, true, 0)
	rt.Sync()

	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("expected ready file to exist when there are no servers: %v", err)
	}

	rt.Cleanup()
	if _, err := os.Stat(readyFile); !os.IsNotExist(err) {
		t.Fatalf("expected ready file to be removed after cleanup, got err=%v", err)
	}
}

func TestReadinessTrackerMultiServerTransitions(t *testing.T) {
	readyFile := filepath.Join(t.TempDir(), "sriovdp-ready")
	rt := newReadinessTracker(readyFile, true, 2)
	rt.Sync()

	if _, err := os.Stat(readyFile); !os.IsNotExist(err) {
		t.Fatalf("expected ready file to be absent before any server is ready")
	}

	rt.SetReady(0, true)
	if _, err := os.Stat(readyFile); !os.IsNotExist(err) {
		t.Fatalf("expected ready file to be absent when only one server is ready")
	}

	rt.SetReady(1, true)
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("expected ready file to exist when all servers are ready: %v", err)
	}

	rt.SetReady(0, false)
	if _, err := os.Stat(readyFile); !os.IsNotExist(err) {
		t.Fatalf("expected ready file to be removed when a server becomes not ready")
	}

	rt.SetReady(0, true)
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("expected ready file to be recreated when server recovers: %v", err)
	}
}

func TestReadinessTrackerDisabled(t *testing.T) {
	readyFile := filepath.Join(t.TempDir(), "sriovdp-ready")
	rt := newReadinessTracker(readyFile, false, 1)
	rt.SetReady(0, true)
	rt.Sync()

	if _, err := os.Stat(readyFile); !os.IsNotExist(err) {
		t.Fatalf("expected ready file not to be created when disabled")
	}
}
