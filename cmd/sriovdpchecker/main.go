// Package main implements sriovdpchecker, a health check utility for the SR-IOV Network Device Plugin.
//
// This tool performs health checks by:
//  1. Reading the device plugin configuration from /etc/pcidp/config.json
//  2. For each resource, checking whether any of its configured PFs are present on this node
//  3. For resources with a present PF, validating that the corresponding Unix socket file
//     exists and is responsive
//
// The checker is typically used as a Docker HEALTHCHECK command to monitor
// the health status of the SR-IOV device plugin container.
//
// With -require-registration it additionally requires that Kubelet has registered each
// resource's device plugin, as recorded by the device plugin in a marker file next to the
// socket. This is meant for a Kubernetes readiness probe; a liveness probe should omit it,
// because a plugin that is serving but not yet registered is not broken.
//
// Exit codes:
//   - 0: All checks passed, device plugin is healthy
//   - 1: One or more checks failed, device plugin is unhealthy
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

const (
	// SockDir is the default directory where Kubernetes device plugin socket files are located.
	// This is the standard kubelet plugins registry directory.
	SockDir = "/var/lib/kubelet/plugins_registry"

	// DefaultConfig is the default location of the SR-IOV device plugin configuration file.
	// This file contains the resource definitions that the plugin manages.
	DefaultConfig = "/etc/pcidp/config.json"

	// sysClassNetDir contains network interfaces on the node.
	sysClassNetDir = "/sys/class/net"
)

// main performs comprehensive health checks for the SR-IOV device plugin.
// It validates that all configured resources have active socket connections,
// which indicates the device plugin is running and responsive.
func main() {
	requireRegistration := flag.Bool("require-registration", false,
		"also fail until Kubelet has registered the device plugin of every applicable resource")
	flag.Parse()

	// Read and parse the device plugin configuration file
	data, err := os.ReadFile(DefaultConfig)
	if err != nil {
		fmt.Printf("Error reading config.json file: %v\n", err)
		os.Exit(1)
	}

	var jsonData map[string]interface{}

	// Unmarshal the JSON configuration data into a map for processing
	err = json.Unmarshal(data, &jsonData)
	if err != nil {
		fmt.Printf("Error unmarshaling JSON data: %v\n", err)
		os.Exit(1)
	}

	// Extract the resourceList array from the configuration
	resourceList, ok := jsonData["resourceList"].([]interface{})
	if !ok {
		fmt.Println("Error: 'resourceList' not found in JSON data or has incorrect format.")
		os.Exit(1)
	}

	// Iterate through each configured resource and perform health checks
	for _, resourceObj := range resourceList {
		resource, ok := resourceObj.(map[string]interface{})
		if !ok {
			fmt.Println("Error: Resource object has incorrect format.")
			os.Exit(1)
		}

		// Extract resource name and optional prefix from configuration
		resourceName, nameOk := resource["resourceName"].(string)
		resourcePrefix, prefixOk := resource["resourcePrefix"].(string)
		if !prefixOk {
			// If resourcePrefix is not present, use an empty string as default
			resourcePrefix = ""
		}

		if resourcePrefix != "" && !utils.ValidResourcePrefix(resourcePrefix) {
			fmt.Println("Invalid resource prefix")
			os.Exit(1)
		}

		if nameOk {
			if !utils.ValidResourceName(resourceName) {
				fmt.Printf("Invalid resource name: %s\n", resourceName)
				os.Exit(1)
			}

			// Skip resources with no configured PFs on this node.
			selectors, hasSelectors := resource["selectors"]
			if hasSelectors && !selectorsHaveLocalPF(selectors, sysClassNetDir) {
				fmt.Printf("Skipping resource %s: none of its configured PFs are present on this node.\n", resourceName)
				continue
			}
			// Construct the socket file name using the naming convention:
			// <resourcePrefix>_<resourceName>.sock
			formattedName := fmt.Sprintf("%s_%s.sock", resourcePrefix, resourceName)
			filePath := filepath.Join(SockDir, formattedName)

			// Verify that the socket file exists on the filesystem
			if _, err := os.Stat(filePath); os.IsNotExist(err) {
				fmt.Printf("Error: File %s does not exist.\n", filePath)
				os.Exit(1)
			}

			// Test connectivity to the Unix domain socket to ensure the plugin is responsive
			// This verifies that the device plugin is actively listening on the socket
			conn, err := net.Dial("unix", filePath)
			if err != nil {
				fmt.Printf("Socket %s is not in the CONNECTED state: %v\n", formattedName, err)
				os.Exit(1)
			}

			// Close the test connection immediately after successful connection
			conn.Close()

			if *requireRegistration && !registrationRecorded(filePath) {
				fmt.Printf("Resource %s is not registered with Kubelet yet.\n", resourceName)
				os.Exit(1)
			}
		} else {
			fmt.Printf("Could not find resourceName in resource configuration.\n")
			os.Exit(1)
		}
	}

	// If we reach here, all health checks passed successfully
	// Exit with code 0 to indicate healthy status
}

// registrationRecorded reports whether the device plugin recorded that Kubelet registered
// the resource server listening on sockPath.
func registrationRecorded(sockPath string) bool {
	_, err := os.Stat(utils.RegistrationMarkerPath(sockPath))
	return err == nil
}

// selectorsHaveLocalPF reports whether selectors have an SR-IOV PF on this node.
// Selectors without pfNames remain applicable.
func selectorsHaveLocalPF(selectors interface{}, netDir string) bool {
	switch selectors := selectors.(type) {
	case map[string]interface{}:
		return selectorHasLocalPF(selectors, netDir)
	case []interface{}:
		if len(selectors) == 0 {
			return true
		}
		for _, selector := range selectors {
			selectorMap, ok := selector.(map[string]interface{})
			if !ok || selectorHasLocalPF(selectorMap, netDir) {
				return true
			}
		}
		return false
	default:
		// Keep checking when the configuration cannot be interpreted.
		return true
	}
}

// selectorHasLocalPF reports whether a selector has no pfNames or names a local SR-IOV PF.
func selectorHasLocalPF(selector map[string]interface{}, netDir string) bool {
	pfNames, ok := selector["pfNames"].([]interface{})
	if !ok || len(pfNames) == 0 {
		return true
	}

	interfaces, err := os.ReadDir(netDir)
	if err != nil {
		// Keep checking when sysfs cannot be read.
		return true
	}

	for _, entry := range pfNames {
		pfName, ok := entry.(string)
		if !ok {
			return true
		}
		baseName := strings.SplitN(pfName, "#", 2)[0]
		for _, iface := range interfaces {
			// Match the device plugin's case-insensitive PF selector.
			if strings.EqualFold(iface.Name(), baseName) {
				_, err := os.Stat(filepath.Join(netDir, iface.Name(), "device", "sriov_totalvfs"))
				if err == nil {
					return true
				}
				if !os.IsNotExist(err) {
					// Keep checking when the PF cannot be inspected.
					return true
				}
			}
		}
	}

	return false
}
