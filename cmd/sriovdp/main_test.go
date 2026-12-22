// Copyright 2026 Intel Corp. All Rights Reserved.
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
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseDaemonFlags runs the daemon startup parsing, as main does: flagInit,
// Parse, then the post-parse defaults. It returns the parameters and the
// positional arguments left over by parsing.
func parseDaemonFlags(t *testing.T, args []string) (*cliParams, []string) {
	t.Helper()
	saved := flag.CommandLine
	flag.CommandLine = flag.NewFlagSet("sriovdp", flag.ContinueOnError)
	t.Cleanup(func() { flag.CommandLine = saved })

	cp := &cliParams{}
	flagInit(cp)
	if err := flag.CommandLine.Parse(args); err != nil {
		t.Fatalf("parse: %v", err)
	}
	applySocketDirDefault(cp)
	return cp, flag.CommandLine.Args()
}

func TestSocketDirFromEnvironmentWithoutFlag(t *testing.T) {
	t.Setenv("SRIOV_HEALTHCHECK_SOCKET_DIR", "/var/run/sriov")
	cp, _ := parseDaemonFlags(t, nil)
	assert.Equal(t, "/var/run/sriov", cp.healthcheckSocketDir)
}

func TestSocketDirFlagOverridesEnvironment(t *testing.T) {
	t.Setenv("SRIOV_HEALTHCHECK_SOCKET_DIR", "/var/run/sriov")
	cp, _ := parseDaemonFlags(t, []string{"-healthcheck-socket-dir=/run/other"})
	assert.Equal(t, "/run/other", cp.healthcheckSocketDir)
}

func TestSocketDirDefaultWithoutEnvironment(t *testing.T) {
	assert.NoError(t, os.Unsetenv("SRIOV_HEALTHCHECK_SOCKET_DIR"))
	cp, _ := parseDaemonFlags(t, nil)
	assert.Equal(t, defaultSocketDir, cp.healthcheckSocketDir)
}

// An empty flag value must not leave the daemon listening on a relative
// socket path while the health client dials the default directory.
func TestSocketDirEmptyFlagFallsBackToEnvironment(t *testing.T) {
	t.Setenv("SRIOV_HEALTHCHECK_SOCKET_DIR", "/var/run/sriov")
	cp, _ := parseDaemonFlags(t, []string{"-healthcheck-socket-dir="})
	assert.Equal(t, "/var/run/sriov", cp.healthcheckSocketDir)
}

func TestSocketDirEmptyFlagFallsBackToDefault(t *testing.T) {
	assert.NoError(t, os.Unsetenv("SRIOV_HEALTHCHECK_SOCKET_DIR"))
	cp, _ := parseDaemonFlags(t, []string{"-healthcheck-socket-dir="})
	assert.Equal(t, defaultSocketDir, cp.healthcheckSocketDir)
}

func TestMisplacedHealthSubcommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "no arguments", args: nil, want: false},
		{name: "health after a bare string flag is a flag value", args: []string{"-healthcheck-socket-dir", "health"}, want: false},
		{name: "health after a self-contained flag", args: []string{"-healthcheck-socket-dir=/var/run", "health"}, want: true},
		{name: "health after a bare boolean flag", args: []string{"-use-cdi", "health", "readiness"}, want: true},
		{name: "health after a boolean flag with a value", args: []string{"-use-cdi=true", "health", "readiness"}, want: true},
		{name: "daemon flag only", args: []string{"-config-file=/etc/pcidp/config.json"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, remaining := parseDaemonFlags(t, tt.args)
			assert.Equal(t, tt.want, misplacedHealthSubcommand(remaining))
		})
	}
}

func TestReadinessReplyMissingReadyIsInvalid(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{name: "missing ready key", body: `{}`, want: healthCheckErrorCode},
		{name: "null ready value", body: `{"ready":null,"healthy_count":0,"total_count":0,"healthy_servers":0}`, want: healthCheckErrorCode},
		{name: "non-boolean ready value", body: `{"ready":"true"}`, want: healthCheckErrorCode},
		{name: "valid ready false", body: `{"ready":false,"healthy_count":0,"total_count":5,"healthy_servers":0}`, want: readinessNotReadyCode},
		{name: "valid ready true", body: `{"ready":true,"healthy_count":2,"total_count":5,"healthy_servers":1}`, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			sock := filepath.Join(dir, "sriovdp.sock")
			ln, err := net.Listen("unix", sock)
			require.NoError(t, err)
			defer ln.Close()
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_, _ = io.Copy(io.Discard, io.LimitReader(conn, 1))
				_, _ = conn.Write([]byte(tt.body + "\n"))
			}()
			assert.Equal(t, tt.want, performHealthCheck(sock, checkTypeReadiness))
		})
	}
}
