// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/factory"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
)

var _ = Describe("VFIO configuration", func() {
	DescribeTable("parses selectors and validates the allocation mode",
		func(deviceType types.DeviceType, selectors, wantMode string, valid bool) {
			config := filepath.Join(GinkgoT().TempDir(), "config.json")
			data := fmt.Sprintf(`{"resourceList":[{"resourceName":"vfio_pool","deviceType":%q,"selectors":%s}]}`, deviceType, selectors)
			Expect(os.WriteFile(config, []byte(data), 0600)).To(Succeed())
			rm := &resourceManager{
				cliParams: cliParams{configFile: config, resourcePrefix: "example.com"},
				rFactory:  factory.NewResourceFactory("example.com", "test", false, false),
			}
			rm.deviceProviders = map[types.DeviceType]types.DeviceProvider{
				types.NetDeviceType:   rm.rFactory.GetDeviceProvider(types.NetDeviceType),
				types.AcceleratorType: rm.rFactory.GetDeviceProvider(types.AcceleratorType),
			}
			Expect(rm.readConfig()).To(Succeed())
			Expect(rm.configList).To(HaveLen(1))
			Expect(rm.validConfigs()).To(Equal(valid))
			if valid {
				Expect(rm.configList[0].VFIOMode).To(Equal(wantMode))
			}
		},
		Entry("legacy by default", types.NetDeviceType, `{"drivers":["vfio-pci"]}`, "legacy", true),
		Entry("native selector object", types.NetDeviceType, `{"drivers":["vfio-pci"],"vfioMode":"iommufd"}`, "iommufd", true),
		Entry("native selector list", types.NetDeviceType, `[{"drivers":["vfio-pci"],"vfioMode":"iommufd"}]`, "iommufd", true),
		Entry("native accelerator", types.AcceleratorType, `[{"drivers":["vfio-pci"],"vfioMode":"iommufd"}]`, "iommufd", true),
		Entry("unknown mode", types.NetDeviceType, `[{"drivers":["vfio-pci"],"vfioMode":"auto"}]`, "", false),
		Entry("mixed effective modes", types.NetDeviceType, `[{"drivers":["vfio-pci"],"vfioMode":"iommufd"},{"drivers":["vfio-pci"]}]`, "", false),
		Entry("consistent native modes", types.NetDeviceType, `[{"drivers":["vfio-pci"],"vfioMode":"iommufd"},{"drivers":["vfio-pci"],"vfioMode":"iommufd"}]`, "iommufd", true),
		Entry("explicit and default legacy", types.NetDeviceType, `[{"drivers":["vfio-pci"],"vfioMode":"legacy"},{"drivers":["vfio-pci"]}]`, "legacy", true),
	)
})
