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

package netdevice_test

import (
	"testing"

	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/factory"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/netdevice"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types/mocks"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

// A link that is down must not change health: the port can still be allocated.
func TestNetPoolLinkDownStaysHealthy(t *testing.T) {
	const addr = "0000:01:10.0"
	fs := &utils.FakeFilesystem{
		Dirs: []string{
			"sys/bus/pci/devices/" + addr + "/net/eth0",
			"sys/bus/pci/drivers/fake",
		},
		Files: map[string][]byte{
			"sys/bus/pci/devices/" + addr + "/net/eth0/operstate": []byte("down\n"),
		},
		Symlinks: map[string]string{
			"sys/bus/pci/devices/" + addr + "/driver": "../../../../bus/pci/drivers/fake",
		},
	}
	defer fs.Use()()

	apiDev := &pluginapi.Device{ID: addr, Health: pluginapi.Healthy}
	dev := &mocks.PciNetDevice{}
	dev.On("GetAPIDevice").Return(apiDev)

	rc := &types.ResourceConfig{ResourceName: "fake", ResourcePrefix: "fake"}
	pool := netdevice.NewNetResourcePool(factory.NewResourceFactory("fake", "fake", true, false).GetNadUtils(),
		rc, map[string]types.HostDevice{addr: dev})

	if err := pool.UpdateDeviceProbeStatus(); err != nil {
		t.Fatalf("UpdateDeviceProbeStatus: %v", err)
	}
	if got := pool.GetDevices()[addr].Health; got != pluginapi.Healthy {
		t.Errorf("link-down device health = %q, want %q", got, pluginapi.Healthy)
	}
}
