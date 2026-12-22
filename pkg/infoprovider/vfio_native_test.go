// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package infoprovider_test

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/jaypipes/ghw"
	"github.com/jaypipes/pcidb"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/unix"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/accelerator"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/factory"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/infoprovider"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/netdevice"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/resources"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

func nativeVFIOFixture() *utils.FakeFilesystem {
	GinkgoHelper()
	var st unix.Stat_t
	Expect(unix.Stat("/dev/null", &st)).To(Succeed())
	number := []byte(fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)))
	fs := &utils.FakeFilesystem{
		Dirs: []string{"sys/bus/pci/devices/0000:af:02.0/vfio-dev/vfio2", "sys/kernel/iommu_groups/172", "dev/vfio/devices", "sys/class/misc/iommu"},
		Files: map[string][]byte{
			"sys/bus/pci/devices/0000:af:02.0/vfio-dev/vfio2/dev": number,
			"sys/class/misc/iommu/dev":                            number,
		},
		Symlinks: map[string]string{
			"sys/bus/pci/devices/0000:af:02.0/driver":      "/sys/bus/pci/drivers/vfio-pci",
			"sys/bus/pci/devices/0000:af:02.0/iommu_group": "../../../../kernel/iommu_groups/172",
			"dev/vfio/devices/vfio2":                       "/dev/null",
			"dev/iommu":                                    "/dev/null",
		},
	}
	DeferCleanup(fs.Use())
	return fs
}

var _ = Describe("Native VFIO provider", func() {
	var fs *utils.FakeFilesystem
	var provider types.DeviceInfoProvider
	var rc *types.ResourceConfig
	BeforeEach(func() {
		fs = nativeVFIOFixture()
		rc = &types.ResourceConfig{DeviceType: types.NetDeviceType, ExcludeTopology: true,
			SelectorObjs: []interface{}{&types.NetDeviceSelectors{
				DeviceSelectors:           types.DeviceSelectors{Drivers: []string{"vfio-pci"}},
				GenericPciDeviceSelectors: types.GenericPciDeviceSelectors{VFIOMode: "iommufd"},
			}},
		}
		Expect(rc.ValidateVFIOConfig()).To(Succeed())
		provider = infoprovider.NewVfioInfoProviderWithConfig("0000:af:02.0", rc)
	})

	It("supplies the cdev and control node without legacy nodes", func() {
		Expect(provider.GetEnvVal()).To(Equal(types.AdditionalInfo{"mode": "iommufd"}))
		specs, err := provider.GetDeviceSpecs()
		Expect(err).NotTo(HaveOccurred())
		Expect(provider.GetEnvVal()).To(Equal(types.AdditionalInfo{
			"mode": "iommufd", "cdev-mount": "/dev/vfio/devices/vfio2", "iommu-mount": "/dev/iommu",
		}))
		Expect(specs).To(ConsistOf(
			&pluginapi.DeviceSpec{HostPath: "/dev/vfio/devices/vfio2", ContainerPath: "/dev/vfio/devices/vfio2", Permissions: "rw"},
			&pluginapi.DeviceSpec{HostPath: "/dev/iommu", ContainerPath: "/dev/iommu", Permissions: "rw"},
		))
	})

	DescribeTable("initializes native metadata during the first pool probe", func(deviceType types.DeviceType) {
		pci := &ghw.PCIDevice{Address: "0000:af:02.0", Vendor: &pcidb.Vendor{ID: "15b3"}, Product: &pcidb.Product{ID: "101e"}}
		rf := factory.NewResourceFactory("example.com", "test", false, false)
		var host types.HostDevice
		var err error
		if deviceType == types.AcceleratorType {
			rc.DeviceType = deviceType
			rc.SelectorObjs = []interface{}{&types.AccelDeviceSelectors{
				DeviceSelectors:           types.DeviceSelectors{Drivers: []string{"vfio-pci"}},
				GenericPciDeviceSelectors: types.GenericPciDeviceSelectors{VFIOMode: "iommufd"},
			}}
			Expect(rc.ValidateVFIOConfig()).To(Succeed())
			host, err = accelerator.NewAccelDevice(pci, rf, rc)
		} else {
			host, err = netdevice.NewPciNetDevice(pci, rf, rc, 0)
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(host.GetEnvVal()["vfio"]).NotTo(HaveKey("cdev-mount"))
		pool := resources.NewResourcePool(rc, map[string]types.HostDevice{pci.Address: host})
		Expect(pool.GetDevices()[pci.Address].Health).To(Equal(pluginapi.Healthy))
		Expect(host.GetEnvVal()["vfio"]).To(Equal(types.AdditionalInfo{
			"mode": "iommufd", "cdev-mount": "/dev/vfio/devices/vfio2", "iommu-mount": "/dev/iommu",
		}))
	},
		Entry("PCI network", types.NetDeviceType),
		Entry("accelerator", types.AcceleratorType),
	)

	DescribeTable("rejects missing or mismatched access without falling back",
		func(path, replacement string) {
			target := filepath.Join(fs.RootDir, path)
			Expect(os.Remove(target)).To(Succeed())
			if replacement != "" {
				Expect(os.Symlink(replacement, target)).To(Succeed())
			}
			specs, err := provider.GetDeviceSpecs()
			Expect(err).To(HaveOccurred())
			Expect(specs).To(BeEmpty())
		},
		Entry("missing cdev", "dev/vfio/devices/vfio2", ""),
		Entry("missing control node", "dev/iommu", ""),
		Entry("wrong control device number", "dev/iommu", "/dev/zero"),
		Entry("missing control identity", "sys/class/misc/iommu/dev", ""),
	)

	It("requires rediscovery after cdev renumbering", func() {
		_, err := provider.GetDeviceSpecs()
		Expect(err).NotTo(HaveOccurred())
		for _, base := range []string{"sys/bus/pci/devices/0000:af:02.0/vfio-dev", "dev/vfio/devices"} {
			Expect(os.Rename(filepath.Join(fs.RootDir, base, "vfio2"), filepath.Join(fs.RootDir, base, "vfio3"))).To(Succeed())
		}
		specs, err := provider.GetDeviceSpecs()
		Expect(err).To(MatchError(ContainSubstring("changed cdev")))
		Expect(specs).To(BeEmpty())
		Expect(provider.GetEnvVal()["cdev-mount"]).To(Equal("/dev/vfio/devices/vfio2"))
	})
})
