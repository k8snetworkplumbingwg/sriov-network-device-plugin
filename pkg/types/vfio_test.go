// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTypes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Types Suite")
}

var _ = Describe("VFIO selector validation", func() {
	DescribeTable("validates native requirements without changing legacy selectors",
		func(raw, mode string, valid bool) {
			selector := &NetDeviceSelectors{}
			Expect(json.Unmarshal([]byte(raw), selector)).To(Succeed())
			rc := &ResourceConfig{DeviceType: NetDeviceType, SelectorObjs: []interface{}{selector}}
			err := rc.ValidateVFIOConfig()
			if !valid {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.VFIOMode).To(Equal(mode))
		},
		Entry("default legacy", `{}`, "legacy", true),
		Entry("explicit legacy", `{"vfioMode":"legacy"}`, "legacy", true),
		Entry("legacy RDMA", `{"isRdma":true,"drivers":["mlx5_core"]}`, "legacy", true),
		Entry("unknown mode", `{"vfioMode":"auto"}`, "", false),
		Entry("native VFIO", `{"vfioMode":"iommufd","drivers":["vfio-pci"]}`, "iommufd", true),
		Entry("native without driver restriction", `{"vfioMode":"iommufd"}`, "", false),
		Entry("native with another driver", `{"vfioMode":"iommufd","drivers":["mlx5_core"]}`, "", false),
		Entry("native with mixed drivers", `{"vfioMode":"iommufd","drivers":["vfio-pci","mlx5_core"]}`, "", false),
		Entry("native RDMA", `{"vfioMode":"iommufd","drivers":["vfio-pci"],"isRdma":true}`, "", false),
		Entry("native vDPA", `{"vfioMode":"iommufd","drivers":["vfio-pci"],"vdpaType":"vhost"}`, "", false),
	)

	It("preserves auxiliary device configuration", func() {
		rc := &ResourceConfig{DeviceType: AuxNetDeviceType, SelectorObjs: []interface{}{&AuxNetDeviceSelectors{}}}
		Expect(rc.ValidateVFIOConfig()).To(Succeed())
		Expect(rc.VFIOMode).To(Equal(VFIOModeLegacy))
	})

	It("rejects null PCI selectors", func() {
		rc := &ResourceConfig{DeviceType: NetDeviceType, SelectorObjs: []interface{}{(*NetDeviceSelectors)(nil)}}
		Expect(rc.ValidateVFIOConfig()).NotTo(Succeed())
	})
})
