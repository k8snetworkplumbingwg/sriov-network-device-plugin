package main

import (
	"os"
	"sync"

	"github.com/golang/glog"
)

const readyFilePath = "/tmp/sriovdp-ready"

type readinessNotifier interface {
	SetReadyCallback(func(bool))
}

// readinessTracker tracks ListAndWatch readiness across all active resource
// servers and keeps the readiness marker file in sync.
type readinessTracker struct {
	mu        sync.Mutex
	readyFile string
	enabled   bool
	states    []bool
}

func newReadinessTracker(readyFile string, enabled bool, numServers int) *readinessTracker {
	return &readinessTracker{
		readyFile: readyFile,
		enabled:   enabled,
		states:    make([]bool, numServers),
	}
}

func (rt *readinessTracker) SetReady(index int, ready bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if index < 0 || index >= len(rt.states) {
		return
	}
	rt.states[index] = ready
	rt.syncLocked()
}

func (rt *readinessTracker) Sync() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.syncLocked()
}

func (rt *readinessTracker) Cleanup() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.enabled {
		return
	}
	if err := os.Remove(rt.readyFile); err != nil && !os.IsNotExist(err) {
		glog.Errorf("failed to remove ready file %s: %v", rt.readyFile, err)
	}
}

func (rt *readinessTracker) syncLocked() {
	if !rt.enabled {
		return
	}
	allReady := true
	for _, ready := range rt.states {
		if !ready {
			allReady = false
			break
		}
	}
	if allReady {
		if err := os.WriteFile(rt.readyFile, []byte("ready\n"), 0o644); err != nil {
			glog.Errorf("failed to write ready file %s: %v", rt.readyFile, err)
		}
		return
	}
	if err := os.Remove(rt.readyFile); err != nil && !os.IsNotExist(err) {
		glog.Errorf("failed to remove ready file %s: %v", rt.readyFile, err)
	}
}
