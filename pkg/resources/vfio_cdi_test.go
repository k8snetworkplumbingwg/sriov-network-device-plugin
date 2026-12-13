// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	cdilib "github.com/container-orchestrated-devices/container-device-interface/pkg/cdi"
	cdispec "github.com/container-orchestrated-devices/container-device-interface/specs-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	oci "github.com/opencontainers/runtime-spec/specs-go"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
)

var _ = Describe("Native VFIO CDI allocation", func() {
	var registry cdilib.Registry
	var good, other *allocationDevice
	var pool *ResourcePoolImpl
	var server *resourceServer
	var specDir string
	BeforeEach(func() {
		registry = cdilib.GetRegistry()
		oldDirs := registry.GetSpecDirectories()
		specDir = GinkgoT().TempDir()
		Expect(registry.Configure(cdilib.WithSpecDirs(specDir), cdilib.WithAutoRefresh(false))).To(Succeed())
		DeferCleanup(func() {
			Expect(registry.Configure(cdilib.WithSpecDirs(oldDirs...), cdilib.WithAutoRefresh(true))).To(Succeed())
		})
		good = nativeAllocationDevice("0000:01:00.1", "/dev/vfio/devices/vfio1")
		other = nativeAllocationDevice("0000:01:00.2", "/dev/vfio/devices/vfio2")
		for _, device := range []*allocationDevice{good, other} {
			// Real harmless character devices supply the metadata used by CDI injection.
			device.specs[0].HostPath = "/dev/null"
			device.specs[1].HostPath = "/dev/zero"
		}
		pool = NewResourcePool(&types.ResourceConfig{ResourceName: "native", VFIOMode: types.VFIOModeIOMMUFD},
			map[string]types.HostDevice{good.id: good, other.id: other})
		resource, err := NewResourceServer("example.com", "test", false, true, pool)
		Expect(err).NotTo(HaveOccurred())
		server = resource.(*resourceServer)
	})

	It("refreshes recovered devices before the next health probe and rejects stale allocations", func() {
		other.err = errors.New("missing cdev")
		Expect(pool.Probe()).To(BeTrue())
		Expect(server.updateCDISpec()).To(Succeed())
		Expect(registry.Refresh()).To(Succeed())
		Expect(registry.DeviceDB().GetDevice("example.com/net-pci=" + good.id)).NotTo(BeNil())
		Expect(registry.DeviceDB().GetDevice("example.com/net-pci=" + other.id)).To(BeNil())

		other.err = nil
		response, err := server.Allocate(context.Background(), allocationRequest(other.id))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.ContainerResponses[0].Devices).To(BeEmpty())
		_, ids, err := cdilib.ParseAnnotations(response.ContainerResponses[0].Annotations)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(Equal([]string{"example.com/net-pci=" + other.id}))
		Expect(server.updateCDISpec()).To(Succeed())
		Expect(registry.Refresh()).To(Succeed())
		device := registry.DeviceDB().GetDevice(ids[0])
		Expect(device).NotTo(BeNil())
		Expect(device.ContainerEdits.DeviceNodes).To(HaveLen(2))
		Expect(pool.GetDevices()[other.id].Health).To(Equal(pluginapi.Unhealthy))

		other.err = errors.New("cdev disappeared")
		response, err = server.Allocate(context.Background(), allocationRequest(other.id))
		Expect(err).To(HaveOccurred())
		Expect(response).To(BeNil())
	})

	It("publishes an empty CDI spec when all native devices become unavailable", func() {
		Expect(server.updateCDISpec()).To(Succeed())
		good.err, other.err = errors.New("missing cdev"), errors.New("missing cdev")
		Expect(pool.Probe()).To(BeTrue())
		Expect(server.updateCDISpec()).To(Succeed())
		Expect(registry.Refresh()).To(Succeed())
		for _, id := range []string{good.id, other.id} {
			Expect(pool.GetDevices()[id].Health).To(Equal(pluginapi.Unhealthy))
			Expect(registry.DeviceDB().GetDevice("example.com/net-pci=" + id)).To(BeNil())
		}
	})

	It("fails allocation when the CDI spec cannot be written", func() {
		// A file in place of the directory fails even when tests run as root.
		blocked := filepath.Join(specDir, "blocked")
		Expect(os.WriteFile(blocked, nil, 0600)).To(Succeed())
		Expect(registry.Configure(cdilib.WithSpecDirs(blocked))).To(Succeed())
		response, err := server.Allocate(context.Background(), allocationRequest(good.id))
		Expect(err).To(MatchError(ContainSubstring("refresh native CDI allocation")))
		Expect(response).To(BeNil())
	})

	DescribeTable("injects multiple cdevs with one shared control node",
		func(externalControl bool) {
			response, err := server.Allocate(context.Background(), allocationRequest(good.id, other.id))
			Expect(err).NotTo(HaveOccurred())
			Expect(response.ContainerResponses[0].Devices).To(BeEmpty())
			_, ids, err := cdilib.ParseAnnotations(response.ContainerResponses[0].Annotations)
			Expect(err).NotTo(HaveOccurred())
			Expect(ids).To(ConsistOf("example.com/net-pci="+good.id, "example.com/net-pci="+other.id))
			if externalControl {
				// Model composition with another provider that also supplies the control node.
				spec := &cdispec.Spec{Version: cdispec.CurrentVersion, Kind: "example.com/iommu", Devices: []cdispec.Device{{
					Name: "control", ContainerEdits: cdispec.ContainerEdits{DeviceNodes: []*cdispec.DeviceNode{{
						Path: "/dev/iommu", HostPath: "/dev/zero", Permissions: "rw",
					}}},
				}}}
				Expect(registry.SpecDB().WriteSpec(spec, "external-iommu")).To(Succeed())
				ids = append(ids, "example.com/iommu=control")
			}
			Expect(registry.Refresh()).To(Succeed())
			spec := &oci.Spec{Process: &oci.Process{}, Linux: &oci.Linux{}}
			unresolved, err := registry.InjectDevices(spec, ids...)
			Expect(err).NotTo(HaveOccurred())
			Expect(unresolved).To(BeEmpty())
			paths := make([]string, 0, len(spec.Linux.Devices))
			for _, device := range spec.Linux.Devices {
				paths = append(paths, device.Path)
				Expect(device.Type).To(Equal("c"))
			}
			Expect(paths).To(ConsistOf("/dev/vfio/devices/vfio1", "/dev/vfio/devices/vfio2", "/dev/iommu"))
		},
		Entry("from the native pool", false),
		Entry("with an additional control-node provider", true),
	)
})
