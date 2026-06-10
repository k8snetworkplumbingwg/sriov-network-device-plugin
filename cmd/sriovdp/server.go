// Copyright 2018 Intel Corp. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/golang/glog"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

const (
	// Socket directory permissions - restrictive for security
	socketDirPermissions = 0o750
	healthCheckDeadline  = 1 * time.Second
	acceptRetryMin       = 5 * time.Millisecond
	acceptRetryMax       = time.Second
)

// Request represents a health check request
type Request struct {
	Check string `json:"check"` // "liveness" or "readiness"
}

// LivenessResponse represents a liveness check response
type LivenessResponse struct {
	Status string `json:"status"` // "alive"
}

// ReadinessResponse represents a readiness check response
type ReadinessResponse struct {
	Ready          bool `json:"ready"`
	HealthyCount   int  `json:"healthy_count"`
	TotalCount     int  `json:"total_count"`
	HealthyServers int  `json:"healthy_servers"`
}

// HealthCheckServer defines the interface for health check server
type HealthCheckServer interface {
	Start() error
	Stop() error
	UpdateDeviceStatus(serverIndex int, devices map[string]*pluginapi.Device)
	// SetExpectedServers records how many resource servers the daemon started.
	// It must be called before Start.
	SetExpectedServers(count int)
}

type healthCheckServerImpl struct {
	socketPath      string
	listener        net.Listener
	stopCh          chan struct{}
	stopOnce        sync.Once
	mu              sync.RWMutex
	serverDevices   map[int]map[string]*pluginapi.Device
	expectedServers int
}

// NewHealthCheckServer creates a new HealthCheckServer instance
func NewHealthCheckServer(socketDir string) HealthCheckServer {
	socketPath := filepath.Join(socketDir, "sriovdp.sock")
	return &healthCheckServerImpl{
		socketPath:    socketPath,
		stopCh:        make(chan struct{}),
		serverDevices: make(map[int]map[string]*pluginapi.Device),
	}
}

// checkSocketDirSafe rejects a socket directory that other users or groups could
// write to without the sticky bit, or that is owned by an untrusted user,
// because such a user could replace the socket.
func checkSocketDirSafe(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("failed to stat socket directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("socket directory %s is not a directory", dir)
	}
	mode := info.Mode()
	if mode.Perm()&0o022 != 0 && mode&os.ModeSticky == 0 {
		return fmt.Errorf("socket directory %s is group- or world-writable without the sticky bit", dir)
	}
	// The owner of a directory can unlink the socket even when the sticky bit
	// is set, so the owner must be trusted: root or the daemon's own user.
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot determine owner of socket directory %s", dir)
	}
	if stat.Uid != 0 && int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("socket directory %s is owned by uid %d, expected root or uid %d", dir, stat.Uid, os.Geteuid())
	}
	return nil
}

// Start starts the health check server
func (h *healthCheckServerImpl) Start() error {
	socketDir := filepath.Dir(h.socketPath)
	if err := os.MkdirAll(socketDir, socketDirPermissions); err != nil {
		return fmt.Errorf("failed to create socket directory %s: %w", socketDir, err)
	}
	if err := checkSocketDirSafe(socketDir); err != nil {
		return err
	}

	// Clean up old socket if it exists
	if err := os.Remove(h.socketPath); err != nil && !os.IsNotExist(err) {
		glog.Warningf("failed to remove old socket %s: %v", h.socketPath, err)
	}

	lis, err := net.Listen("unix", h.socketPath)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", h.socketPath, err)
	}

	h.listener = lis
	glog.Infof("HealthCheckServer listening on %s", h.socketPath)

	go h.acceptLoop()
	return nil
}

// acceptLoop accepts incoming connections and routes them to handlers
func (h *healthCheckServerImpl) acceptLoop() {
	var retryDelay time.Duration
	for {
		select {
		case <-h.stopCh:
			return
		default:
			conn, err := h.listener.Accept()
			if err != nil {
				select {
				case <-h.stopCh:
					return
				default:
					glog.Errorf("Accept error: %v", err)
					retryDelay = nextAcceptRetryDelay(retryDelay)
					time.Sleep(retryDelay)
					continue
				}
			}
			retryDelay = 0
			go h.handleConnection(conn)
		}
	}
}

// nextAcceptRetryDelay returns the capped exponential backoff after an Accept error
func nextAcceptRetryDelay(prev time.Duration) time.Duration {
	if prev == 0 {
		return acceptRetryMin
	}
	if next := prev * 2; next < acceptRetryMax {
		return next
	}
	return acceptRetryMax
}

// handleConnection handles a single client connection
func (h *healthCheckServerImpl) handleConnection(conn net.Conn) {
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(healthCheckDeadline)); err != nil {
		glog.Warningf("failed to set deadline: %v", err)
		return
	}

	decoder := json.NewDecoder(conn)
	var req Request

	if err := decoder.Decode(&req); err != nil {
		glog.Warningf("Failed to decode request: %v", err)
		return
	}

	encoder := json.NewEncoder(conn)

	switch req.Check {
	case checkTypeLiveness:
		if err := encoder.Encode(LivenessResponse{Status: statusAlive}); err != nil {
			glog.Warningf("failed to encode liveness response: %v", err)
		}
	case checkTypeReadiness:
		h.mu.RLock()
		healthyCount, totalCount, healthyServers, ready := h.computeStatus()
		h.mu.RUnlock()

		if err := encoder.Encode(ReadinessResponse{
			Ready:          ready,
			HealthyCount:   healthyCount,
			TotalCount:     totalCount,
			HealthyServers: healthyServers,
		}); err != nil {
			glog.Warningf("failed to encode readiness response: %v", err)
		}
	default:
		glog.Warningf("Unknown check type: %s", req.Check)
	}
}

// computeStatus aggregates device health across all servers and derives the
// readiness result. A node with no configured resource servers has nothing to
// manage and is ready. Otherwise, every configured server must have published
// a snapshot and at least one device must be healthy. Callers must hold h.mu
// for reading.
func (h *healthCheckServerImpl) computeStatus() (healthyCount, totalCount, healthyServers int, ready bool) {
	for _, devices := range h.serverDevices {
		healthyInServer := 0
		for _, dev := range devices {
			if dev == nil {
				continue
			}
			totalCount++
			if dev.Health == pluginapi.Healthy {
				healthyCount++
				healthyInServer++
			}
		}
		if healthyInServer > 0 {
			healthyServers++
		}
	}
	if h.expectedServers == 0 {
		ready = true
	} else {
		ready = len(h.serverDevices) >= h.expectedServers && healthyCount > 0
	}
	return
}

// SetExpectedServers records how many resource servers the daemon started so
// readiness can tell "no devices on this node" apart from "servers have not
// reported yet". Guards against a wedged probe loop reporting ready forever.
func (h *healthCheckServerImpl) SetExpectedServers(count int) {
	if count < 0 {
		count = 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expectedServers = count
}

// UpdateDeviceStatus updates the device status for a specific server
func (h *healthCheckServerImpl) UpdateDeviceStatus(serverIndex int, devices map[string]*pluginapi.Device) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Copy each device so later probe updates to the pool do not race with reads here
	devicesCopy := make(map[string]*pluginapi.Device, len(devices))
	for k, v := range devices {
		if v == nil {
			continue
		}
		devicesCopy[k] = &pluginapi.Device{ID: v.ID, Health: v.Health, Topology: v.Topology}
	}
	h.serverDevices[serverIndex] = devicesCopy
}

// Stop stops the health check server and cleans up. It is safe to call more than once.
func (h *healthCheckServerImpl) Stop() error {
	h.stopOnce.Do(func() { close(h.stopCh) })
	if h.listener != nil {
		if err := h.listener.Close(); err != nil {
			glog.Warningf("failed to close listener: %v", err)
		}
	}
	if err := os.Remove(h.socketPath); err != nil && !os.IsNotExist(err) {
		glog.Warningf("failed to remove socket %s: %v", h.socketPath, err)
	}
	glog.Infof("HealthCheckServer stopped")
	return nil
}
