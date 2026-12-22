// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/infoprovider"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types/mocks"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

// The fixture replaces hardware discovery. Allocation and aggregation remain real.
type allocationDevice struct {
	types.HostDevice
	provider types.DeviceInfoProvider
	id       string
	specs    []*pluginapi.DeviceSpec
	err      error
}

func (d *allocationDevice) GetAPIDevice() *pluginapi.Device {
	return &pluginapi.Device{ID: d.id, Health: pluginapi.Healthy}
}
func (d *allocationDevice) GetDeviceSpecs() ([]*pluginapi.DeviceSpec, error) {
	if d.provider != nil {
		return d.provider.GetDeviceSpecs()
	}
	return d.specs, d.err
}
func (d *allocationDevice) GetEnvVal() map[string]types.AdditionalInfo {
	if d.provider != nil {
		return map[string]types.AdditionalInfo{d.provider.GetName(): d.provider.GetEnvVal()}
	}
	return map[string]types.AdditionalInfo{}
}
func (d *allocationDevice) GetMounts() []*pluginapi.Mount { return nil }

var _ = Describe("Default legacy allocation", func() {
	It("rejects a missing device without returning the valid part of the request", func() {
		dev := &allocationDevice{id: "0000:01:00.1", specs: []*pluginapi.DeviceSpec{{HostPath: "/dev/vfio/1"}}}
		pool := NewResourcePool(&types.ResourceConfig{ResourceName: "legacy"}, map[string]types.HostDevice{dev.id: dev})
		server := mustNewResourceServer("example.com", "test", false, false, pool).(*resourceServer)

		response, err := server.Allocate(context.Background(), allocationRequest(dev.id))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.ContainerResponses[0].Devices).To(Equal(dev.specs))

		response, err = server.Allocate(context.Background(), allocationRequest(dev.id, "unknown"))
		Expect(err).To(MatchError(ContainSubstring("does not contain device unknown")))
		Expect(response).To(BeNil())
	})
})

var _ = Describe("Native VFIO health", func() {
	It("skips probing without a configuration", func() {
		Expect(NewResourcePool(nil, nil).Probe()).To(BeFalse())
	})

	It("serves the previous snapshot while device inspection is blocked", func() {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		dev := &mocks.HostDevice{}
		dev.On("GetAPIDevice").Return(&pluginapi.Device{ID: "vf"})
		dev.On("GetDeviceSpecs").Return(nil, nil).Once()
		dev.On("GetDeviceSpecs").Return(func() ([]*pluginapi.DeviceSpec, error) {
			close(started)
			<-release
			return nil, errors.New("missing cdev")
		})
		pool := NewResourcePool(&types.ResourceConfig{VFIOMode: types.VFIOModeIOMMUFD}, map[string]types.HostDevice{"vf": dev})
		changed := make(chan bool, 1)
		go func() { changed <- pool.Probe() }()
		Eventually(started).Should(BeClosed())

		health := make(chan string, 1)
		go func() { health <- pool.GetDevices()["vf"].Health }()
		Eventually(health).Should(Receive(Equal(pluginapi.Healthy)))
		release <- struct{}{}
		Eventually(changed).Should(Receive(BeTrue()))
		Expect(pool.GetDevices()["vf"].Health).To(Equal(pluginapi.Unhealthy))
	})
})

var _ = Describe("VFIO allocation", func() {
	var good, other, bad *allocationDevice
	var pool *ResourcePoolImpl
	var server *resourceServer
	BeforeEach(func() {
		good = nativeAllocationDevice("0000:01:00.1", "/dev/vfio/devices/vfio1")
		other = nativeAllocationDevice("0000:01:00.2", "/dev/vfio/devices/vfio2")
		bad = &allocationDevice{id: "0000:01:00.3", err: errors.New("missing cdev")}
		pool = NewResourcePool(&types.ResourceConfig{ResourceName: "native", VFIOMode: types.VFIOModeIOMMUFD},
			map[string]types.HostDevice{good.id: good, other.id: other, bad.id: bad})
		resource, err := NewResourceServer("example.com", "test", false, false, pool)
		Expect(err).NotTo(HaveOccurred())
		server = resource.(*resourceServer)
	})

	It("deduplicates the control node for multiple native devices", func() {
		response, err := server.Allocate(context.Background(), allocationRequest(good.id, other.id))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.ContainerResponses).To(HaveLen(1))
		Expect(response.ContainerResponses[0].Devices).To(ConsistOf(good.specs[0], other.specs[0], good.specs[1]))
	})

	DescribeTable("fails the entire allocation for invalid requests", func(ids []string) {
		response, err := server.Allocate(context.Background(), allocationRequest(ids...))
		Expect(err).To(HaveOccurred())
		Expect(response).To(BeNil())
	},
		Entry("unavailable device", []string{"0000:01:00.1", "0000:01:00.3"}),
		Entry("unknown device", []string{"0000:01:00.1", "unknown"}),
	)

	It("returns no partial response when a later container request fails", func() {
		request := allocationRequest(good.id)
		request.ContainerRequests = append(request.ContainerRequests, &pluginapi.ContainerAllocateRequest{DevicesIds: []string{bad.id}})
		response, err := server.Allocate(context.Background(), request)
		Expect(err).To(HaveOccurred())
		Expect(response).To(BeNil())
	})

	It("reports native device loss and recovery", func() {
		Expect(pool.GetDevices()[bad.id].Health).To(Equal(pluginapi.Unhealthy))
		bad.err = nil
		Expect(pool.Probe()).To(BeTrue())
		Expect(pool.GetDevices()[bad.id].Health).To(Equal(pluginapi.Healthy))
		Expect(pool.Probe()).To(BeFalse())
		bad.err = errors.New("cdev removed")
		Expect(pool.Probe()).To(BeTrue())
		Expect(pool.GetDevices()[bad.id].Health).To(Equal(pluginapi.Unhealthy))
	})
})

func nativeAllocationDevice(id, path string) *allocationDevice {
	return &allocationDevice{id: id, specs: []*pluginapi.DeviceSpec{
		{HostPath: path, ContainerPath: path, Permissions: "rw"},
		{HostPath: "/dev/iommu", ContainerPath: "/dev/iommu", Permissions: "rw"},
	}}
}

func allocationRequest(ids ...string) *pluginapi.AllocateRequest {
	return &pluginapi.AllocateRequest{ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: ids}}}
}

var _ = Describe("UIO allocation metadata", func() {
	It("resolves device specs before generating the first allocation's metadata", func() {
		fs := utils.FakeFilesystem{Dirs: []string{"sys/bus/pci/devices/0000:02:00.0/uio/uio0"}}
		DeferCleanup(fs.Use())
		device := &allocationDevice{id: "0000:02:00.0", provider: infoprovider.NewUioInfoProvider("0000:02:00.0")}
		pool := NewResourcePool(&types.ResourceConfig{ResourceName: "uio"}, map[string]types.HostDevice{device.id: device})
		server, err := NewResourceServer("example.com", "test", false, false, pool)
		Expect(err).NotTo(HaveOccurred())
		response, err := server.(*resourceServer).Allocate(context.Background(), allocationRequest(device.id))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.ContainerResponses[0].Envs["PCIDEVICE_EXAMPLE_COM_UIO_INFO"]).To(ContainSubstring(`"mount":"/dev/uio0"`))
	})
})
