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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

func TestNewHealthCheckServer(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)
	require.NotNil(t, hcs)

	// Verify socket path is constructed correctly
	expectedPath := filepath.Join(tmpDir, "sriovdp.sock")
	impl := hcs.(*healthCheckServerImpl)
	assert.Equal(t, expectedPath, impl.socketPath)
}

func TestHealthCheckServerStart(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	// Verify socket file was created
	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	_, err = os.Stat(socketPath)
	require.NoError(t, err, "socket file should exist")
}

func TestHealthCheckServerStop(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	err := hcs.Start()
	require.NoError(t, err)

	// Verify socket exists
	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	_, err = os.Stat(socketPath)
	require.NoError(t, err)

	// Stop server
	err = hcs.Stop()
	require.NoError(t, err)

	// Verify socket is removed
	_, err = os.Stat(socketPath)
	assert.Error(t, err, "socket should be removed after stop")
}

func TestHealthCheckServerLivenessCheck(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	// Connect and send liveness request
	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	require.NoError(t, err)
	defer conn.Close()

	// Send request
	encoder := json.NewEncoder(conn)
	err = encoder.Encode(map[string]string{"check": "liveness"})
	require.NoError(t, err)

	// Read response
	decoder := json.NewDecoder(conn)
	var resp LivenessResponse
	err = decoder.Decode(&resp)
	require.NoError(t, err)

	assert.Equal(t, "alive", resp.Status)
}

func TestHealthCheckServerReadinessCheckEmpty(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)
	// One resource server is configured but has not published a snapshot yet.
	hcs.SetExpectedServers(1)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	// Connect and send readiness request
	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	require.NoError(t, err)
	defer conn.Close()

	// Send request
	encoder := json.NewEncoder(conn)
	err = encoder.Encode(map[string]string{"check": "readiness"})
	require.NoError(t, err)

	// Read response
	decoder := json.NewDecoder(conn)
	var resp ReadinessResponse
	err = decoder.Decode(&resp)
	require.NoError(t, err)

	// No devices added yet
	assert.False(t, resp.Ready)
	assert.Equal(t, 0, resp.HealthyCount)
	assert.Equal(t, 0, resp.TotalCount)
	assert.Equal(t, 0, resp.HealthyServers)
}

// A node with no configured resource servers has nothing to manage, so an
// empty device map is ready. This keeps hardware-free nodes Ready and lets
// DaemonSet rollouts proceed.
func TestHealthCheckServerReadinessNoServersMeansReady(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	require.NoError(t, err)
	defer conn.Close()

	encoder := json.NewEncoder(conn)
	err = encoder.Encode(map[string]string{"check": "readiness"})
	require.NoError(t, err)

	decoder := json.NewDecoder(conn)
	var resp ReadinessResponse
	err = decoder.Decode(&resp)
	require.NoError(t, err)

	assert.True(t, resp.Ready)
	assert.Equal(t, 0, resp.TotalCount)
}

// A configured server that never publishes a snapshot must not report ready.
func TestHealthCheckServerReadinessWaitsForAllServers(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)
	hcs.SetExpectedServers(2)

	devices := map[string]*pluginapi.Device{
		"dev0": {ID: "dev0", Health: pluginapi.Healthy},
	}
	hcs.UpdateDeviceStatus(0, devices)

	impl := hcs.(*healthCheckServerImpl)
	impl.mu.RLock()
	healthyCount, totalCount, healthyServers, ready := impl.computeStatus()
	impl.mu.RUnlock()
	assert.Equal(t, 1, healthyCount)
	assert.Equal(t, 1, totalCount)
	assert.Equal(t, 1, healthyServers)
	assert.False(t, ready, "server 1 never reported")

	hcs.UpdateDeviceStatus(1, map[string]*pluginapi.Device{
		"dev1": {ID: "dev1", Health: pluginapi.Unhealthy},
	})

	impl.mu.RLock()
	healthyCount, totalCount, healthyServers, ready = impl.computeStatus()
	impl.mu.RUnlock()
	assert.Equal(t, 1, healthyCount)
	assert.Equal(t, 2, totalCount)
	assert.Equal(t, 1, healthyServers)
	assert.True(t, ready, "all servers reported and one device is healthy")
}

func TestHealthCheckServerReadinessCheckWithDevices(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)
	hcs.SetExpectedServers(1)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	// Update device status for server 0
	devices := map[string]*pluginapi.Device{
		"dev0": {
			ID:     "dev0",
			Health: pluginapi.Healthy,
		},
		"dev1": {
			ID:     "dev1",
			Health: pluginapi.Unhealthy,
		},
	}
	hcs.UpdateDeviceStatus(0, devices)

	// Connect and send readiness request
	socketPath := filepath.Join(tmpDir, "sriovdp.sock")
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	require.NoError(t, err)
	defer conn.Close()

	// Send request
	encoder := json.NewEncoder(conn)
	err = encoder.Encode(map[string]string{"check": "readiness"})
	require.NoError(t, err)

	// Read response
	decoder := json.NewDecoder(conn)
	var resp ReadinessResponse
	err = decoder.Decode(&resp)
	require.NoError(t, err)

	// Should be ready with 1 healthy device
	assert.True(t, resp.Ready)
	assert.Equal(t, 1, resp.HealthyCount)
	assert.Equal(t, 2, resp.TotalCount)
	assert.Equal(t, 1, resp.HealthyServers)
}

func TestHealthCheckServerConcurrentConnections(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	err := hcs.Start()
	require.NoError(t, err)
	defer hcs.Stop() //nolint:errcheck

	socketPath := filepath.Join(tmpDir, "sriovdp.sock")

	// Test 5 concurrent connections
	const clients = 5
	errs := make(chan error, clients)
	for i := 0; i < clients; i++ {
		go func() {
			errs <- queryLiveness(socketPath)
		}()
	}

	for i := 0; i < clients; i++ {
		assert.NoError(t, <-errs)
	}
}

// queryLiveness sends a liveness request and checks the reply.
// It only returns errors, so it is safe to call from a goroutine.
func queryLiveness(socketPath string) error {
	conn, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := json.NewEncoder(conn).Encode(map[string]string{"check": "liveness"}); err != nil {
		return err
	}

	var resp LivenessResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return err
	}
	if resp.Status != "alive" {
		return fmt.Errorf("unexpected status %q", resp.Status)
	}
	return nil
}

func TestHealthCheckServerUpdateDeviceStatus(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)

	devices := map[string]*pluginapi.Device{
		"dev0": {
			ID:     "dev0",
			Health: pluginapi.Healthy,
		},
	}

	// Update status for server 0
	hcs.UpdateDeviceStatus(0, devices)

	// Verify status was updated
	impl := hcs.(*healthCheckServerImpl)
	impl.mu.RLock()
	defer impl.mu.RUnlock()

	assert.Contains(t, impl.serverDevices, 0)
	assert.Contains(t, impl.serverDevices[0], "dev0")
	assert.Equal(t, pluginapi.Healthy, impl.serverDevices[0]["dev0"].Health)
}

func TestHealthCheckServerComputeStatus(t *testing.T) {
	tmpDir := t.TempDir()
	hcs := NewHealthCheckServer(tmpDir)
	impl := hcs.(*healthCheckServerImpl)
	impl.SetExpectedServers(2)

	// Add devices for server 0
	impl.UpdateDeviceStatus(0, map[string]*pluginapi.Device{
		"dev0": {ID: "dev0", Health: pluginapi.Healthy},
		"dev1": {ID: "dev1", Health: pluginapi.Unhealthy},
	})

	// Add devices for server 1
	impl.UpdateDeviceStatus(1, map[string]*pluginapi.Device{
		"dev2": {ID: "dev2", Health: pluginapi.Healthy},
	})

	// Compute status
	impl.mu.RLock()
	healthyCount, totalCount, healthyServers, ready := impl.computeStatus()
	impl.mu.RUnlock()

	assert.Equal(t, 2, healthyCount, "should have 2 healthy devices")
	assert.Equal(t, 3, totalCount, "should have 3 total devices")
	assert.Equal(t, 2, healthyServers, "should have 2 healthy servers")
	assert.True(t, ready, "all servers reported and devices are healthy")
}

func TestNextAcceptRetryDelay(t *testing.T) {
	assert.Equal(t, acceptRetryMin, nextAcceptRetryDelay(0))
	assert.Equal(t, 2*acceptRetryMin, nextAcceptRetryDelay(acceptRetryMin))
	assert.Equal(t, acceptRetryMax, nextAcceptRetryDelay(acceptRetryMax))
	assert.Equal(t, acceptRetryMax, nextAcceptRetryDelay(acceptRetryMax-1))
}

func TestCheckSocketDirSafe(t *testing.T) {
	tests := []struct {
		name    string
		mode    os.FileMode
		wantErr bool
	}{
		{name: "private directory", mode: 0o750, wantErr: false},
		{name: "world-writable with sticky bit", mode: os.ModeSticky | 0o777, wantErr: false},
		{name: "world-writable without sticky bit", mode: 0o777, wantErr: true},
		{name: "group-writable without sticky bit", mode: 0o770, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sock")
			require.NoError(t, os.Mkdir(dir, 0o700))
			require.NoError(t, os.Chmod(dir, tt.mode))

			err := checkSocketDirSafe(dir)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestCheckSocketDirSafeRejectsNonDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	assert.Error(t, checkSocketDirSafe(path))
}

// The directory owner can replace the socket even with the sticky bit set,
// so an untrusted owner must be rejected. Requires root to chown.
func TestCheckSocketDirSafeRejectsUntrustedOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("chown requires root")
	}
	dir := filepath.Join(t.TempDir(), "sock")
	require.NoError(t, os.Mkdir(dir, 0o750))
	require.NoError(t, os.Chown(dir, 65534, -1))

	err := checkSocketDirSafe(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "owned by uid")
}
