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
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/golang/glog"
)

const (
	defaultConfig         = "/etc/pcidp/config.json"
	defaultSocketDir      = "/tmp"
	healthSubcommand      = "health"
	checkTypeHelp         = "help"
	checkTypeLiveness     = "liveness"
	checkTypeReadiness    = "readiness"
	statusAlive           = "alive"
	healthCheckTimeout    = 1 * time.Second
	healthCheckErrorCode  = 2
	readinessNotReadyCode = 1
)

// healthcheckSocketDirDefault returns the environment override, if set, or the built-in default.
// Flags are parsed after this value is chosen, so an explicit flag still wins.
func healthcheckSocketDirDefault() string {
	if envDir := os.Getenv("SRIOV_HEALTHCHECK_SOCKET_DIR"); envDir != "" {
		return envDir
	}
	return defaultSocketDir
}

// misplacedHealthSubcommand reports whether the health subcommand survived
// daemon flag parsing as a positional argument. The flag package applies the
// registered flag types: "-healthcheck-socket-dir health" consumes health as a
// string flag value, while a bare boolean like "-use-cdi" leaves health
// behind as a positional argument, which means a flag came before the
// subcommand.
func misplacedHealthSubcommand(args []string) bool {
	return len(args) > 0 && args[0] == healthSubcommand
}

// applySocketDirDefault restores the default socket directory when the flag
// was set empty, so the daemon and "sriovdp health" resolve the same path for
// "-healthcheck-socket-dir=".
func applySocketDirDefault(cp *cliParams) {
	if cp.healthcheckSocketDir == "" {
		cp.healthcheckSocketDir = healthcheckSocketDirDefault()
	}
}

// flagInit parse command line flags
func flagInit(cp *cliParams) {
	flag.StringVar(&cp.configFile, "config-file", defaultConfig,
		"JSON device pool config file location")
	flag.StringVar(&cp.resourcePrefix, "resource-prefix", "intel.com",
		"resource name prefix used for K8s extended resource")
	flag.BoolVar(&cp.useCdi, "use-cdi", false,
		"Use Container Device Interface to expose devices in containers")
	flag.StringVar(&cp.healthcheckSocketDir, "healthcheck-socket-dir", healthcheckSocketDirDefault(),
		"Unix socket directory for health/readiness checks")

	// Custom usage function
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage of %s:\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s [flags]              - Start the device plugin daemon\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s health <check>      - Perform health checks\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "\nFor health check help:\n")
		fmt.Fprintf(os.Stderr, "  %s health -h\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "\nDaemon flags:\n")
		flag.PrintDefaults()
	}
}

func main() {
	// Check if this is a health check invocation (before flag parsing)
	if len(os.Args) > 1 && os.Args[1] == healthSubcommand {
		os.Exit(runHealthCheck(os.Args[2:], healthcheckSocketDirDefault()))
	}

	cp := &cliParams{}
	flagInit(cp)
	flag.Parse()

	// A flag before the "health" subcommand would otherwise start the daemon.
	// The flag package consumed flag values according to each flag's type, so
	// any remaining positional argument is not a value.
	if misplacedHealthSubcommand(flag.Args()) {
		fmt.Fprintf(os.Stderr, "Error: 'health' must be the first argument, before any flags\n")
		printHealthCheckUsage()
		os.Exit(healthCheckErrorCode)
	}
	applySocketDirDefault(cp)

	rm := newResourceManager(cp)

	glog.Infof("resource manager reading configs")
	if err := rm.readConfig(); err != nil {
		glog.Errorf("error getting resources from file %v", err)
		return
	}

	if len(rm.configList) < 1 {
		glog.Errorf("no resource configuration; exiting")
		return // No config found
	}

	// Validate configs
	if !rm.validConfigs() {
		glog.Fatalf("Exiting.. one or more invalid configuration(s) given")
		return
	}
	glog.Infof("Discovering host devices")
	if err := rm.discoverHostDevices(); err != nil {
		glog.Errorf("error discovering host devices%v", err)
		return
	}

	glog.Infof("Initializing resource servers")
	if err := rm.initServers(); err != nil {
		glog.Errorf("error initializing resource servers %v", err)
		return
	}

	glog.Infof("Starting all servers...")
	if err := rm.startAllServers(); err != nil {
		glog.Errorf("error starting resource servers %v\n", err)
		return
	}
	glog.Infof("All servers started.")
	glog.Infof("Listening for term signals")
	// respond to syscalls for termination
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)

	// Catch termination signals
	sig := <-sigCh
	glog.Infof("Received signal \"%v\", shutting down.", sig)
	if err := rm.stopAllServers(); err != nil {
		glog.Errorf("stopping servers produced error: %s", err.Error())
	}
	if err := rm.cleanupCDISpecs(); err != nil {
		glog.Errorf("cleaning up CDI Specs produced error: %s", err.Error())
	}
}

// printHealthCheckUsage prints the help text for the health check subcommand
func printHealthCheckUsage() {
	fmt.Fprintf(os.Stderr, "Usage: %s health [-healthcheck-socket-dir=<dir>] <liveness|readiness>\n", os.Args[0])
	fmt.Fprintf(os.Stderr, "\nChecks:\n")
	fmt.Fprintf(os.Stderr, "  liveness   - Check if daemon is running and responsive\n")
	fmt.Fprintf(os.Stderr, "  readiness  - Check if devices are detected and ready for allocation\n")
	fmt.Fprintf(os.Stderr, "\nFlags:\n")
	fmt.Fprintf(os.Stderr, "  -healthcheck-socket-dir  Directory where health check socket is located (default: %s)\n", defaultSocketDir)
	fmt.Fprintf(os.Stderr, "\nEnvironment:\n")
	fmt.Fprintf(os.Stderr, "  SRIOV_HEALTHCHECK_SOCKET_DIR  Override socket directory\n")
	fmt.Fprintf(os.Stderr, "\nExamples:\n")
	fmt.Fprintf(os.Stderr, "  %s health liveness\n", os.Args[0])
	fmt.Fprintf(os.Stderr, "  %s health -healthcheck-socket-dir=/var/run readiness\n", os.Args[0])
}

// validateHealthCheckArgs validates and extracts check type and socket directory from args
func validateHealthCheckArgs(args []string) (string, string, error) {
	healthFs := flag.NewFlagSet("health", flag.ContinueOnError)
	healthFs.SetOutput(io.Discard)
	healthFs.Usage = func() {}
	socketDir := ""
	healthFs.StringVar(&socketDir, "healthcheck-socket-dir", "",
		"Directory where health check socket is located")

	if err := healthFs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return "", "", fmt.Errorf("help")
		}
		return "", "", err
	}

	remaining := healthFs.Args()
	if len(remaining) == 0 {
		return "", "", fmt.Errorf("no check type provided")
	}

	checkType := remaining[0]
	if checkType == checkTypeHelp {
		return "", "", fmt.Errorf("help")
	}

	if len(remaining) > 1 {
		for _, arg := range remaining[1:] {
			if arg == "--help" || arg == "-h" || arg == checkTypeHelp {
				return "", "", fmt.Errorf("help")
			}
		}
		return "", "", fmt.Errorf("unexpected arguments: %v", remaining[1:])
	}

	if checkType != checkTypeLiveness && checkType != checkTypeReadiness {
		return "", "", fmt.Errorf("invalid check type %q (expected '%s' or '%s')", checkType, checkTypeLiveness, checkTypeReadiness)
	}

	return checkType, socketDir, nil
}

// performHealthCheck sends a health check request and prints the result.
// One deadline bounds the whole exchange so it ends before the probe timeout.
func performHealthCheck(socketPath, checkType string) int {
	deadline := time.Now().Add(healthCheckTimeout)
	//nolint:gosec // G704: local Unix socket path from a trusted CLI flag, not a network URL
	conn, err := net.DialTimeout("unix", socketPath, time.Until(deadline))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to connect to socket %s: %v\n", socketPath, err)
		return healthCheckErrorCode
	}
	defer conn.Close()

	_ = conn.SetDeadline(deadline)

	if err := json.NewEncoder(conn).Encode(Request{Check: checkType}); err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to send request: %v\n", err)
		return healthCheckErrorCode
	}

	dec := json.NewDecoder(conn)
	switch checkType {
	case checkTypeLiveness:
		var resp LivenessResponse
		if err := dec.Decode(&resp); err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to read response: %v\n", err)
			return healthCheckErrorCode
		}
		return handleLivenessCheck(resp)
	case checkTypeReadiness:
		var body json.RawMessage
		if err := dec.Decode(&body); err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to read response: %v\n", err)
			return healthCheckErrorCode
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid readiness response: %v\n", err)
			return healthCheckErrorCode
		}
		rawReady, hasReady := fields["ready"]
		if !hasReady || bytes.Equal(bytes.TrimSpace(rawReady), []byte("null")) {
			fmt.Fprintf(os.Stderr, "Error: invalid readiness response: ready is missing or null\n")
			return healthCheckErrorCode
		}
		var resp ReadinessResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid readiness response: %v\n", err)
			return healthCheckErrorCode
		}
		return handleReadinessCheck(resp)
	default:
		fmt.Fprintf(os.Stderr, "Error: unknown check type: %s\n", checkType)
		return healthCheckErrorCode
	}
}

// handleLivenessCheck reports the liveness result
func handleLivenessCheck(resp LivenessResponse) int {
	if resp.Status == statusAlive {
		fmt.Println("OK: daemon is alive")
		return 0
	}
	fmt.Fprintf(os.Stderr, "ERROR: daemon not responding correctly\n")
	return healthCheckErrorCode
}

// handleReadinessCheck reports the readiness result. A not-ready answer can
// mean no healthy devices or a resource server that never reported, so the
// wording states the counts only, not a cause.
func handleReadinessCheck(resp ReadinessResponse) int {
	if resp.Ready {
		fmt.Printf("OK: ready (%d/%d devices healthy)\n", resp.HealthyCount, resp.TotalCount)
		return 0
	}
	fmt.Printf("NOT READY: %d/%d devices healthy\n", resp.HealthyCount, resp.TotalCount)
	return readinessNotReadyCode
}

// runHealthCheck performs a health check against the health check socket
func runHealthCheck(args []string, envSocketDir string) int {
	checkType, socketDir, err := validateHealthCheckArgs(args)
	if err != nil {
		if err.Error() == "help" {
			printHealthCheckUsage()
		} else {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			printHealthCheckUsage()
		}
		return healthCheckErrorCode
	}

	// Resolve socket directory: CLI flag > environment > built-in default
	if socketDir == "" {
		socketDir = envSocketDir
	}

	socketPath := filepath.Join(socketDir, "sriovdp.sock")
	return performHealthCheck(socketPath, checkType)
}
