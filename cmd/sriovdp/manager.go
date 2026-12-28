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
	"os"

	"github.com/golang/glog"
	"github.com/jaypipes/ghw"
	"k8s.io/apimachinery/pkg/util/validation"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	cdiPkg "github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/cdi"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/factory"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

const (
	socketSuffix = "sock"
)

// cliParams presents CLI parameters for SR-IOV Network Device Plugin
type cliParams struct {
	configFile           string
	resourcePrefix       string
	useCdi               bool
	healthcheckSocketDir string
}

// resourceManager manages resources for SR-IOV Network Device Plugin binaries
type resourceManager struct {
	cliParams
	pluginWatchMode   bool
	rFactory          types.ResourceFactory
	configList        []*types.ResourceConfig
	resourceServers   []types.ResourceServer
	deviceProviders   map[types.DeviceType]types.DeviceProvider
	cdi               cdiPkg.CDI
	healthCheckServer HealthCheckServer
}

// newResourceManager initiates a new instance of resourceManager
func newResourceManager(cp *cliParams) *resourceManager {
	pluginWatchMode := utils.DetectPluginWatchMode(types.SockDir)
	if pluginWatchMode {
		glog.Infof("Using Kubelet Plugin Registry Mode")
	} else {
		glog.Infof("Using Deprecated Device Plugin Registry Path")
	}

	rf := factory.NewResourceFactory(cp.resourcePrefix, socketSuffix, pluginWatchMode, cp.useCdi)
	dp := make(map[types.DeviceType]types.DeviceProvider)
	for k := range types.SupportedDevices {
		dp[k] = rf.GetDeviceProvider(k)
	}

	hcs := NewHealthCheckServer(cp.healthcheckSocketDir)

	return &resourceManager{
		cliParams:         *cp,
		pluginWatchMode:   pluginWatchMode,
		rFactory:          rf,
		deviceProviders:   dp,
		cdi:               cdiPkg.New(),
		healthCheckServer: hcs,
	}
}

// readConfig reads and validate configurations from Config file
func (rm *resourceManager) readConfig() error {
	resources := &types.ResourceConfList{}
	rawBytes, err := os.ReadFile(rm.configFile)

	if err != nil {
		return fmt.Errorf("error reading file %s, %v", rm.configFile, err)
	}

	glog.Infof("raw ResourceList: %s", rawBytes)
	if err = json.Unmarshal(rawBytes, resources); err != nil {
		return fmt.Errorf("error unmarshalling raw bytes %v please make sure the config is in json format", err)
	}

	for i := range resources.ResourceList {
		conf := &resources.ResourceList[i]
		// Validate deviceType
		if conf.DeviceType == "" {
			conf.DeviceType = types.NetDeviceType // Default to NetDeviceType
		} else if _, ok := types.SupportedDevices[conf.DeviceType]; !ok {
			return fmt.Errorf("unsupported deviceType:  \"%s\"", conf.DeviceType)
		}
		if conf.SelectorObjs, err = rm.rFactory.GetDeviceFilter(conf); err == nil {
			rm.configList = append(rm.configList, &resources.ResourceList[i])
		} else {
			glog.Warningf("unable to get SelectorObj from selectors list:'%s' for deviceType: %s error: %s",
				*conf.Selectors, conf.DeviceType, err)
		}
	}
	glog.Infof("unmarshalled ResourceList: %+v", resources.ResourceList)
	return nil
}

func (rm *resourceManager) initServers() error {
	err := rm.cleanupCDISpecs()
	if err != nil {
		glog.Errorf("Unable to delete CDI specs: %v", err)
		return err
	}
	rf := rm.rFactory
	glog.Infof("number of config: %d\n", len(rm.configList))
	deviceAllocated := make(map[string]bool)
	for _, rc := range rm.configList {
		// Create new ResourcePool
		glog.Infof("Creating new ResourcePool: %s", rc.ResourceName)
		glog.Infof("DeviceType: %+v", rc.DeviceType)
		dp, ok := rm.deviceProviders[rc.DeviceType]
		if !ok {
			glog.Infof("Unable to get device provider from deviceType: %s", rc.DeviceType)
			return fmt.Errorf("error getting device provider")
		}

		filteredDevices := make([]types.HostDevice, 0)

		for index := range rc.SelectorObjs {
			devices := dp.GetDevices(rc, index)
			partialFilteredDevices, err := dp.GetFilteredDevices(devices, rc, index)
			if err != nil {
				glog.Errorf("initServers(): error getting filtered devices for config %+v: %q", rc, err)
			}
			partialFilteredDevices = rm.excludeAllocatedDevices(partialFilteredDevices, deviceAllocated)
			glog.Infof("initServers(): selector index %d will register %d devices", index, len(partialFilteredDevices))
			filteredDevices = append(filteredDevices, partialFilteredDevices...)
		}
		if len(filteredDevices) < 1 {
			glog.Infof("no devices in device pool, skipping creating resource server for %s", rc.ResourceName)
			continue
		}
		rPool, err := rm.rFactory.GetResourcePool(rc, filteredDevices)
		if err != nil {
			glog.Errorf("initServers(): error creating ResourcePool with config %+v: %q", rc, err)
			return err
		}
		// Create ResourceServer with this ResourcePool
		s, err := rf.GetResourceServer(rPool)
		if err != nil {
			glog.Errorf("initServers(): error creating ResourceServer: %v", err)
			return err
		}
		glog.Infof("New resource server is created for %s ResourcePool", rc.ResourceName)
		rm.resourceServers = append(rm.resourceServers, s)
	}

	// Set up health check callbacks for all resource servers
	for i, rs := range rm.resourceServers {
		// Capture index in closure
		serverIndex := i
		if err := rs.SetHealthCheckCallback(func(devices map[string]*pluginapi.Device) {
			rm.healthCheckServer.UpdateDeviceStatus(serverIndex, devices)
		}); err != nil {
			return fmt.Errorf("failed to set health check callback: %w", err)
		}
	}

	return nil
}

func (rm *resourceManager) excludeAllocatedDevices(filteredDevices []types.HostDevice, deviceAllocated map[string]bool) []types.HostDevice {
	filteredDevicesTemp := []types.HostDevice{}
	for _, dev := range filteredDevices {
		if !deviceAllocated[dev.GetDeviceID()] {
			deviceAllocated[dev.GetDeviceID()] = true
			filteredDevicesTemp = append(filteredDevicesTemp, dev)
		} else {
			glog.Warningf("Cannot add device [%s]. Already allocated.", dev.GetDeviceID())
		}
	}
	return filteredDevicesTemp
}

func (rm *resourceManager) startAllServers() error {
	// Tell the health server how many resource servers exist so readiness can
	// distinguish "no devices on this node" from "servers never reported".
	rm.healthCheckServer.SetExpectedServers(len(rm.resourceServers))

	// Start health check server first
	if err := rm.healthCheckServer.Start(); err != nil {
		return fmt.Errorf("failed to start health check server: %w", err)
	}

	for _, rs := range rm.resourceServers {
		if err := rs.Start(); err != nil {
			return err
		}

		// start watcher
		if !rm.pluginWatchMode {
			go rs.Watch()
		}
	}
	return nil
}

func (rm *resourceManager) stopAllServers() error {
	// Stop the health check server even if a resource server fails, so its socket is removed
	defer func() {
		if err := rm.healthCheckServer.Stop(); err != nil {
			glog.Errorf("error stopping health check server: %v", err)
		}
	}()

	for _, rs := range rm.resourceServers {
		if err := rs.Stop(); err != nil {
			return err
		}
	}
	return nil
}

// Validate configurations
func (rm *resourceManager) validConfigs() bool {
	resourceNames := make(map[string]string) // resource names placeholder

	for _, conf := range rm.configList {
		// check if name contains acceptable characters
		if !utils.ValidResourceName(conf.ResourceName) {
			glog.Errorf("resource name \"%s\" contains invalid characters", conf.ResourceName)
			return false
		}

		// resourcePrefix might be overridden for a given resource pool
		resourcePrefix := rm.cliParams.resourcePrefix
		if conf.ResourcePrefix != "" {
			resourcePrefix = conf.ResourcePrefix
		}
		if errs := validation.IsDNS1123Subdomain(resourcePrefix); len(errs) > 0 {
			glog.Errorf("invalid resource prefix %q: %v", resourcePrefix, errs)
			return false
		}

		resourceName := resourcePrefix + "/" + conf.ResourceName

		glog.Infof("validating resource name \"%s\"", resourceName)

		// ensure that resource name is unique
		if _, exists := resourceNames[resourceName]; exists {
			// resource name already exist
			glog.Errorf("resource name \"%s\" already exists", resourceName)
			return false
		}

		// Check if the DeviceType is valid
		if _, ok := types.SupportedDevices[conf.DeviceType]; !ok {
			glog.Errorf("unsupported deviceType:  \"%s\" already exists", conf.DeviceType)
			return false
		}

		// Check DeviceType-specific configuration
		if !rm.deviceProviders[conf.DeviceType].ValidConfig(conf) {
			return false
		}

		resourceNames[resourceName] = resourceName
	}

	return true
}

func (rm *resourceManager) discoverHostDevices() error {
	pci, err := ghw.PCI()
	if err != nil {
		return fmt.Errorf("discoverHostDevices(): error getting PCI info: %v", err)
	}

	if len(pci.Devices) == 0 {
		glog.Warningf("discoverHostDevices(): no PCI network device found")
	}

	for k, v := range types.SupportedDevices {
		if dp, ok := rm.deviceProviders[k]; ok {
			if err := dp.AddTargetDevices(pci.Devices, v); err != nil {
				glog.Errorf("adding supported device identifier '%d' to device provider failed: %s", v, err.Error())
			}
		}
	}
	return nil
}

func (rm *resourceManager) cleanupCDISpecs() error {
	if rm.cliParams.useCdi {
		if err := rm.cdi.CleanupSpecs(); err != nil {
			return fmt.Errorf("unable to delete CDI specs: %v", err)
		}
	}
	return nil
}
