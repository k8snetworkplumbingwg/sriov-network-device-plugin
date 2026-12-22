/*
 * SPDX-FileCopyrightText: Copyright (c) 2022 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package auxnetdevice_test

import (
	"path/filepath"
	"testing"

	"github.com/jaypipes/ghw"
	"github.com/jaypipes/pcidb"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/auxnetdevice"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/factory"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/infoprovider"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	tmocks "github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types/mocks"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils/mocks"
)

func newPciDevice(pciAddr string) *ghw.PCIDevice {
	return &ghw.PCIDevice{
		Address: pciAddr,
		Vendor:  &pcidb.Vendor{ID: "15b3"},
		Product: &pcidb.Product{ID: "a2d6"},
	}
}

func TestAuxnetdevice(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Auxnetdevice Suite")
}

var _ = Describe("AuxNetDevice", func() {
	Describe("creating new AuxNetDevice", func() {
		t := GinkgoT()
		Context("successfully", func() {
			It("should populate fields", func() {
				fs := &utils.FakeFilesystem{
					Dirs: []string{
						"sys/bus/pci/devices/0000:00:00.1/net/net0",
						"sys/bus/pci/drivers/mlx5_core",
					},
					Symlinks: map[string]string{
						"sys/bus/pci/devices/0000:00:00.1/driver": "../../../../bus/pci/drivers/mlx5_core",
					},
					Files: map[string][]byte{"sys/bus/pci/devices/0000:00:00.1/numa_node": []byte("0")},
				}
				defer fs.Use()()
				utils.SetDefaultMockNetlinkProvider()
				auxDevID := "mlx5_core.sf.0"
				fakeSriovnetProvider := mocks.SriovnetProvider{}
				fakeSriovnetProvider.
					On("GetUplinkRepresentorFromAux", auxDevID).Return("net0", nil).
					On("GetPfPciFromAux", auxDevID).Return("0000:00:00.1", nil).
					On("GetSfIndexByAuxDev", auxDevID).Return(1, nil).
					On("GetNetDevicesFromAux", auxDevID).Return([]string{"eth0"}, nil)
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)

				f := factory.NewResourceFactory("fake", "fake", true, false)
				in := newPciDevice("0000:00:00.1")
				rc := &types.ResourceConfig{}

				dev, err := auxnetdevice.NewAuxNetDevice(in, auxDevID, f, rc, 0)
				Expect(err).NotTo(HaveOccurred())
				Expect(dev).NotTo(BeNil())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				Expect(dev.GetNetName()).To(Equal("eth0"))
				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(1))
				pci, exist := envs["generic"]["deviceID"]
				Expect(exist).To(BeTrue())
				Expect(pci).To(Equal("mlx5_core.sf.0"))
				Expect(dev.GetDeviceSpecs()).To(BeEmpty())
				Expect(dev.IsRdma()).To(BeFalse())
				Expect(dev.GetLinkType()).To(Equal("fakeLinkType"))
				Expect(dev.GetFuncID()).To(Equal(1))
				Expect(dev.GetAPIDevice().Topology.Nodes[0].ID).To(Equal(int64(0)))
				Expect(dev.GetAuxType()).To(Equal("sf"))
				fakeSriovnetProvider.AssertExpectations(t)
			})
		})
		Context("with two devices but only one of them being RDMA", func() {
			rc := &types.ResourceConfig{
				ResourceName:   "fake",
				ResourcePrefix: "fake",
				DeviceType:     types.AuxNetDeviceType,
				SelectorObjs: []interface{}{&types.AuxNetDeviceSelectors{
					GenericNetDeviceSelectors: types.GenericNetDeviceSelectors{IsRdma: true},
				},
				}}
			fs := &utils.FakeFilesystem{
				Dirs: []string{
					"sys/bus/pci/devices/0000:00:00.1",
					"sys/bus/pci/devices/0000:00:00.2",
					"sys/bus/pci/drivers/mlx5_core",
				},
				Symlinks: map[string]string{
					"sys/bus/pci/devices/0000:00:00.1/driver": "../../../../bus/pci/drivers/mlx5_core",
					"sys/bus/pci/devices/0000:00:00.2/driver": "../../../../bus/pci/drivers/mlx5_core",
				},
			}

			rdma1 := &tmocks.RdmaSpec{}
			// fake1 will have 2 RDMA device specs
			fake1ds := []*pluginapi.DeviceSpec{
				{ContainerPath: "/fake/path", HostPath: "/dev/fake1a"},
				{ContainerPath: "/fake/path", HostPath: "/dev/fake1b"},
			}
			rdma1.On("IsRdma").Return(true).
				On("GetRdmaDeviceSpec").Return(fake1ds).
				On("GetRdmaDeviceName").Return("mlx5_3")

			rdma2 := &tmocks.RdmaSpec{}
			rdma2.On("IsRdma").Return(false)

			f := &tmocks.ResourceFactory{}

			pciAddr1 := "0000:00:00.1"
			pciAddr2 := "0000:00:00.2"
			auxDevName1 := "mlx5_core.eth.1"
			auxDevName2 := "mlx5_core.eth-rep.2"
			mockInfo1 := &tmocks.DeviceInfoProvider{}
			mockEnv1 := types.AdditionalInfo{"deviceID": auxDevName1}
			mockInfo1.On("GetName").Return("generic")
			mockInfo1.On("GetEnvVal").Return(mockEnv1)
			mockInfo1.On("GetDeviceSpecs").Return(nil, nil)
			mockInfo1.On("GetMounts").Return(nil)
			mockInfo2 := &tmocks.DeviceInfoProvider{}
			mockEnv2 := types.AdditionalInfo{"deviceID": auxDevName2}
			mockInfo2.On("GetName").Return("generic")
			mockInfo2.On("GetEnvVal").Return(mockEnv2)
			mockInfo2.On("GetDeviceSpecs").Return(nil, nil)
			mockInfo2.On("GetMounts").Return(nil)
			f.On("GetDefaultInfoProvider", auxDevName1, "mlx5_core", mock.AnythingOfType("*types.ResourceConfig")).Return([]types.DeviceInfoProvider{mockInfo1}).
				On("GetDefaultInfoProvider", auxDevName2, "mlx5_core", mock.AnythingOfType("*types.ResourceConfig")).Return([]types.DeviceInfoProvider{mockInfo2}).
				On("GetRdmaSpec", types.AuxNetDeviceType, auxDevName1).Return(rdma1).
				On("GetRdmaSpec", types.AuxNetDeviceType, auxDevName2).Return(rdma2)

			fakeSriovnetProvider := mocks.SriovnetProvider{}
			fakeSriovnetProvider.On("GetUplinkRepresentorFromAux", auxDevName1).Return("net0", nil).
				On("GetPfPciFromAux", auxDevName1).Return("0000:00:00.0", nil).
				On("GetSfIndexByAuxDev", auxDevName1).Return(1, nil).
				On("GetNetDevicesFromAux", auxDevName1).Return([]string{"eth0"}, nil).
				On("GetUplinkRepresentorFromAux", auxDevName2).Return("net0", nil).
				On("GetPfPciFromAux", auxDevName2).Return("0000:00:00.0", nil).
				On("GetSfIndexByAuxDev", auxDevName2).Return(2, nil).
				On("GetNetDevicesFromAux", auxDevName2).Return([]string{"eth1"}, nil)

			in1 := newPciDevice(pciAddr1)
			in2 := newPciDevice(pciAddr2)

			It("should populate Rdma device specs if isRdma", func() {
				defer fs.Use()()
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)
				dev, err := auxnetdevice.NewAuxNetDevice(in1, auxDevName1, f, rc, 0)

				Expect(err).NotTo(HaveOccurred())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				Expect(dev.IsRdma()).To(BeTrue())
				Expect(dev.GetDeviceSpecs()).To(HaveLen(2)) // 2x Rdma devs
				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(2))
				_, exist := envs["generic"]
				Expect(exist).To(BeTrue())
				pci, exist := envs["generic"]["deviceID"]
				Expect(exist).To(BeTrue())
				Expect(pci).To(Equal(auxDevName1))
				Expect(exist).To(BeTrue())
				Expect(dev.GetMounts()).To(BeEmpty())
				Expect(dev.GetAuxType()).To(Equal("eth"))
				mockInfo1.AssertExpectations(t)
				rdma1.AssertExpectations(t)
			})
			It("but not otherwise", func() {
				defer fs.Use()()
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)
				dev, err := auxnetdevice.NewAuxNetDevice(in2, auxDevName2, f, rc, 0)

				Expect(err).NotTo(HaveOccurred())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(1))
				_, exist := envs["generic"]
				Expect(exist).To(BeTrue())
				pci, exist := envs["generic"]["deviceID"]
				Expect(exist).To(BeTrue())
				Expect(pci).To(Equal(auxDevName2))
				Expect(exist).To(BeTrue())
				Expect(dev.IsRdma()).To(BeFalse())
				Expect(dev.GetDeviceSpecs()).To(BeEmpty())
				Expect(dev.GetMounts()).To(BeEmpty())
				Expect(dev.GetAuxType()).To(Equal("eth-rep"))
				mockInfo2.AssertExpectations(t)
				rdma2.AssertExpectations(t)
			})
			It("should not populate Rdma device specs if the selector index does not specify isRdma", func() {
				defer fs.Use()()
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)
				rc = &types.ResourceConfig{
					ResourceName:   "fake",
					ResourcePrefix: "fake",
					DeviceType:     types.AuxNetDeviceType,
					SelectorObjs: []interface{}{&types.AuxNetDeviceSelectors{
						GenericNetDeviceSelectors: types.GenericNetDeviceSelectors{IsRdma: true},
					}, &types.AuxNetDeviceSelectors{
						GenericNetDeviceSelectors: types.GenericNetDeviceSelectors{IsRdma: false},
					}}}
				// passing an RDMA capable device, but selector index chooses the IsRdma: false selector
				dev, err := auxnetdevice.NewAuxNetDevice(in1, auxDevName1, f, rc, 1)

				Expect(err).NotTo(HaveOccurred())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(1))
				_, exist := envs["generic"]
				Expect(exist).To(BeTrue())
				pci, exist := envs["generic"]["deviceID"]
				Expect(exist).To(BeTrue())
				Expect(pci).To(Equal(auxDevName1))
				Expect(exist).To(BeTrue())
				Expect(dev.IsRdma()).To(BeFalse())
				Expect(dev.GetDeviceSpecs()).To(BeEmpty())
				Expect(dev.GetMounts()).To(BeEmpty())
				Expect(dev.GetAuxType()).To(Equal("eth"))
				mockInfo1.AssertExpectations(t)
				rdma1.AssertExpectations(t)
			})
		})
		Context("with additional info fields", func() {
			It("should populate additional info fields", func() {
				fs := &utils.FakeFilesystem{
					Dirs: []string{
						"sys/bus/pci/devices/0000:00:00.1/net/net0",
						"sys/bus/pci/drivers/mlx5_core",
					},
					Symlinks: map[string]string{
						"sys/bus/pci/devices/0000:00:00.1/driver": "../../../../bus/pci/drivers/mlx5_core",
					},
					Files: map[string][]byte{"sys/bus/pci/devices/0000:00:00.1/numa_node": []byte("0")},
				}
				defer fs.Use()()
				utils.SetDefaultMockNetlinkProvider()
				auxDevID := "mlx5_core.sf.0"
				token := "3e49019f-412f-4f02-824e-4cd195944205"
				addintionalInfo := make(map[string]types.AdditionalInfo)
				addintionalInfo["*"] = map[string]string{"token": token}
				fakeSriovnetProvider := mocks.SriovnetProvider{}
				fakeSriovnetProvider.
					On("GetUplinkRepresentorFromAux", auxDevID).Return("net0", nil).
					On("GetPfPciFromAux", auxDevID).Return("0000:00:00.1", nil).
					On("GetSfIndexByAuxDev", auxDevID).Return(1, nil).
					On("GetNetDevicesFromAux", auxDevID).Return([]string{"eth0"}, nil)
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)

				f := factory.NewResourceFactory("fake", "fake", true, false)
				in := newPciDevice("0000:00:00.1")
				rc := &types.ResourceConfig{
					ResourceName:   "fake",
					ResourcePrefix: "fake",
					DeviceType:     types.AuxNetDeviceType,
					AdditionalInfo: addintionalInfo}

				dev, err := auxnetdevice.NewAuxNetDevice(in, auxDevID, f, rc, 0)
				Expect(err).NotTo(HaveOccurred())
				Expect(dev).NotTo(BeNil())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				Expect(dev.GetNetName()).To(Equal("eth0"))
				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(2))
				pci, exist := envs["generic"]["deviceID"]
				Expect(exist).To(BeTrue())
				Expect(pci).To(Equal("mlx5_core.sf.0"))
				extra, exist := envs["extra"]["token"]
				Expect(exist).To(BeTrue())
				Expect(extra).To(Equal(token))
				Expect(dev.GetDeviceSpecs()).To(BeEmpty())
				Expect(dev.IsRdma()).To(BeFalse())
				Expect(dev.GetLinkType()).To(Equal("fakeLinkType"))
				Expect(dev.GetFuncID()).To(Equal(1))
				Expect(dev.GetAPIDevice().Topology.Nodes[0].ID).To(Equal(int64(0)))
				Expect(dev.GetAuxType()).To(Equal("sf"))
				fakeSriovnetProvider.AssertExpectations(t)
			})
		})

		Context("with needVhostNet", func() {
			It("should provide expected environment variables and mounts", func() {
				fs := &utils.FakeFilesystem{
					Dirs: []string{
						"sys/bus/pci/devices/0000:00:00.1/net/net0",
						"sys/bus/pci/drivers/mlx5_core",
						"dev/net/tun",
						"dev/vhost-net",
					},
					Symlinks: map[string]string{
						"sys/bus/pci/devices/0000:00:00.1/driver": "../../../../bus/pci/drivers/mlx5_core",
					},
					Files: map[string][]byte{"sys/bus/pci/devices/0000:00:00.1/numa_node": []byte("0")},
				}
				defer fs.Use()()

				infoprovider.HostNet = filepath.Join(fs.RootDir, "dev/vhost-net")
				infoprovider.HostTun = filepath.Join(fs.RootDir, "dev/net/tun")

				utils.SetDefaultMockNetlinkProvider()
				auxDevID := "mlx5_core.sf.0"
				fakeSriovnetProvider := mocks.SriovnetProvider{}
				fakeSriovnetProvider.
					On("GetUplinkRepresentorFromAux", auxDevID).Return("net0", nil).
					On("GetPfPciFromAux", auxDevID).Return("0000:00:00.1", nil).
					On("GetSfIndexByAuxDev", auxDevID).Return(1, nil).
					On("GetNetDevicesFromAux", auxDevID).Return([]string{"eth0"}, nil)
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)

				f := factory.NewResourceFactory("fake", "fake", true, false)
				in := newPciDevice("0000:00:00.1")
				rc := &types.ResourceConfig{
					ResourceName:   "fake",
					ResourcePrefix: "fake",
					DeviceType:     types.AuxNetDeviceType,
					SelectorObjs: []interface{}{&types.AuxNetDeviceSelectors{
						GenericNetDeviceSelectors: types.GenericNetDeviceSelectors{
							NeedVhostNet: true,
						},
					}}}

				dev, err := auxnetdevice.NewAuxNetDevice(in, auxDevID, f, rc, 0)
				Expect(err).NotTo(HaveOccurred())
				Expect(dev).NotTo(BeNil())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				Expect(dev.GetNetName()).To(Equal("eth0"))

				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(2))
				// validate device ID env var
				Expect(envs).To(HaveKey("generic"))
				Expect(envs["generic"]).To(HaveKeyWithValue("deviceID", "mlx5_core.sf.0"))
				// validate vhost env vars
				Expect(envs).To(HaveKey("vhost"))
				Expect(envs["vhost"]).To(HaveKeyWithValue("net-mount", "/dev/vhost-net"))
				Expect(envs["vhost"]).To(HaveKeyWithValue("tun-mount", "/dev/net/tun"))

				// validate mounts
				devSpecs, err := dev.GetDeviceSpecs()
				Expect(err).NotTo(HaveOccurred())
				Expect(devSpecs).To(HaveLen(2))
				Expect(devSpecs).To(ConsistOf(
					And(HaveField("HostPath", "/dev/vhost-net"), HaveField("ContainerPath", "/dev/vhost-net")),
					And(HaveField("HostPath", "/dev/net/tun"), HaveField("ContainerPath", "/dev/net/tun")),
				))

				Expect(dev.GetLinkType()).To(Equal("fakeLinkType"))
				Expect(dev.GetFuncID()).To(Equal(1))
				Expect(dev.GetAPIDevice().Topology.Nodes[0].ID).To(Equal(int64(0)))
				Expect(dev.GetAuxType()).To(Equal("sf"))
				fakeSriovnetProvider.AssertExpectations(t)
			})

			It("should not contain vhost related environment variables and mounts if vhost-net device does not exist", func() {
				fs := &utils.FakeFilesystem{
					Dirs: []string{
						"sys/bus/pci/devices/0000:00:00.1/net/net0",
						"sys/bus/pci/drivers/mlx5_core",
					},
					Symlinks: map[string]string{
						"sys/bus/pci/devices/0000:00:00.1/driver": "../../../../bus/pci/drivers/mlx5_core",
					},
					Files: map[string][]byte{"sys/bus/pci/devices/0000:00:00.1/numa_node": []byte("0")},
				}
				defer fs.Use()()

				infoprovider.HostNet = filepath.Join(fs.RootDir, "dev/vhost-net")
				infoprovider.HostTun = filepath.Join(fs.RootDir, "dev/net/tun")

				utils.SetDefaultMockNetlinkProvider()
				auxDevID := "mlx5_core.sf.0"
				fakeSriovnetProvider := mocks.SriovnetProvider{}
				fakeSriovnetProvider.
					On("GetUplinkRepresentorFromAux", auxDevID).Return("net0", nil).
					On("GetPfPciFromAux", auxDevID).Return("0000:00:00.1", nil).
					On("GetSfIndexByAuxDev", auxDevID).Return(1, nil).
					On("GetNetDevicesFromAux", auxDevID).Return([]string{"eth0"}, nil)
				utils.SetSriovnetProviderInst(&fakeSriovnetProvider)

				f := factory.NewResourceFactory("fake", "fake", true, false)
				in := newPciDevice("0000:00:00.1")
				rc := &types.ResourceConfig{
					ResourceName:   "fake",
					ResourcePrefix: "fake",
					DeviceType:     types.AuxNetDeviceType,
					SelectorObjs: []interface{}{&types.AuxNetDeviceSelectors{
						GenericNetDeviceSelectors: types.GenericNetDeviceSelectors{
							NeedVhostNet: true,
						},
					}}}

				dev, err := auxnetdevice.NewAuxNetDevice(in, auxDevID, f, rc, 0)
				Expect(err).NotTo(HaveOccurred())
				Expect(dev).NotTo(BeNil())
				Expect(dev.GetDriver()).To(Equal("mlx5_core"))
				Expect(dev.GetNetName()).To(Equal("eth0"))

				envs := dev.GetEnvVal()
				Expect(envs).To(HaveLen(1))
				// validate device ID env var
				Expect(envs).To(HaveKey("generic"))
				Expect(envs["generic"]).To(HaveKeyWithValue("deviceID", "mlx5_core.sf.0"))

				// validate no mounts
				Expect(dev.GetDeviceSpecs()).To(BeEmpty())
				Expect(dev.GetLinkType()).To(Equal("fakeLinkType"))
				Expect(dev.GetFuncID()).To(Equal(1))
				Expect(dev.GetAPIDevice().Topology.Nodes[0].ID).To(Equal(int64(0)))
				Expect(dev.GetAuxType()).To(Equal("sf"))
				fakeSriovnetProvider.AssertExpectations(t)
			})
		})
	})
})
