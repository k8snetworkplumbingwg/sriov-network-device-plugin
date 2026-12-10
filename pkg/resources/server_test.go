package resources

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	cdilib "github.com/container-orchestrated-devices/container-device-interface/pkg/cdi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"

	CDImocks "github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/cdi/mocks"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/types/mocks"
	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

func mustNewResourceServer(prefix, suffix string, pluginWatch, useCdi bool, rp types.ResourcePool) types.ResourceServer {
	GinkgoHelper()
	rs, err := NewResourceServer(prefix, suffix, pluginWatch, useCdi, rp)
	Expect(err).NotTo(HaveOccurred())
	return rs
}

var _ = Describe("Server", func() {
	Describe("creating new instance of resource server", func() {
		Context("valid arguments are passed", func() {
			var rs *resourceServer
			rp := mocks.ResourcePool{}
			BeforeEach(func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp.On("GetResourceName").Return("fakename")
			})
			It("should have the properties correctly assigned when plugin watcher enabled", func() {
				// Create ResourceServer with plugin watch mode enabled
				obj := mustNewResourceServer("fakeprefix", "fakesuffix", true, false, &rp)
				rs = obj.(*resourceServer)
				Expect(rs.resourcePool.GetResourceName()).To(Equal("fakename"))
				Expect(rs.resourceNamePrefix).To(Equal("fakeprefix"))
				Expect(rs.endPoint).To(Equal("fakeprefix_fakename.fakesuffix"))
				Expect(rs.pluginWatch).To(BeTrue())
				Expect(rs.sockPath).To(Equal(filepath.Join(types.SockDir, "fakeprefix_fakename.fakesuffix")))
			})
			It("should have the properties correctly assigned when plugin watcher disabled", func() {
				// Create ResourceServer with plugin watch mode disabled
				obj := mustNewResourceServer("fakeprefix", "fakesuffix", false, false, &rp)
				rs = obj.(*resourceServer)
				Expect(rs.resourcePool.GetResourceName()).To(Equal("fakename"))
				Expect(rs.resourceNamePrefix).To(Equal("fakeprefix"))
				Expect(rs.endPoint).To(Equal("fakeprefix_fakename.fakesuffix"))
				Expect(rs.pluginWatch).To(BeFalse())
				Expect(rs.sockPath).To(Equal(filepath.Join(types.DeprecatedSockDir,
					"fakeprefix_fakename.fakesuffix")))
			})
		})
		It("rejects a socket path outside the plugin directory", func() {
			rp := mocks.ResourcePool{}
			rp.On("GetResourceName").Return("fakename")

			obj, err := NewResourceServer("../../../../escape", "fakesuffix", true, false, &rp)

			Expect(err).To(MatchError(ContainSubstring("escapes base directory")))
			Expect(obj).To(BeNil())
		})
	})
	DescribeTable("registering with Kubelet",
		func(shouldRunServer, shouldEnablePluginWatch, shouldServerFail, shouldFail bool) {
			t := GinkgoT()
			var err error
			fs := &utils.FakeFilesystem{}
			defer fs.Use()()
			rp := mocks.ResourcePool{}
			rp.On("Probe").Return(false)
			rp.On("GetResourceName").Return("fakename")
			rp.On("CleanDeviceInfoFile", "fakeprefix").Return(nil)

			// Use faked dir as socket dir
			types.SockDir = fs.RootDir
			types.DeprecatedSockDir = fs.RootDir

			obj := mustNewResourceServer("fakeprefix", "fakesuffix", shouldEnablePluginWatch, false, &rp)
			rs := obj.(*resourceServer)

			registrationServer := createFakeRegistrationServer(fs.RootDir,
				"fakeprefix_fakename.fakesuffix", shouldServerFail, shouldEnablePluginWatch)

			if shouldRunServer {
				if shouldEnablePluginWatch {
					_ = rs.Start()
					rp.AssertCalled(t, "CleanDeviceInfoFile", "fakeprefix")
				} else {
					_ = os.MkdirAll(pluginapi.DevicePluginPath, 0755)
					registrationServer.start()
				}
			}
			if shouldEnablePluginWatch {
				err = registrationServer.registerPlugin()
			} else {
				err = rs.register()
			}
			if shouldFail {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if shouldRunServer {
				if shouldEnablePluginWatch {
					rs.grpcServer.Stop()
				} else {
					registrationServer.stop()
				}
			}
		},
		Entry("when can't connect to Kubelet should fail", false, false, true, true),
		Entry("when device plugin unable to register with Kubelet should fail", true, false, true, true),
		Entry("when Kubelet unable to register with device plugin should fail", true, true, true, true),
		Entry("successfully shouldn't fail", true, false, false, false),
		Entry("successfully shouldn't fail with plugin watcher enabled", true, true, false, false),
	)
	Describe("initializating server", func() {
		Context("in all scenarios", func() {
			var err error
			BeforeEach(func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp := mocks.ResourcePool{}
				rp.On("GetResourceName").Return("fake.com")
				rs := mustNewResourceServer("fakeprefix", "fakesuffix", true, false, &rp).(*resourceServer)
				err = rs.Init()
			})
			It("should never fail", func() {
				Expect(err).NotTo(HaveOccurred())
			})
		})
	})
	Describe("resource server lifecycle", func() {
		// integration-like test for the resource server (positive cases)
		var (
			fakeConf *types.ResourceConfig
			fs       *utils.FakeFilesystem
		)
		t := GinkgoT()
		BeforeEach(func() {
			var selectors json.RawMessage
			err := selectors.UnmarshalJSON([]byte(`[{"devices": ["fakeid"]}]`))
			Expect(err).NotTo(HaveOccurred())

			fakeConf = &types.ResourceConfig{
				ResourceName: "fake",
				Selectors:    &selectors,
			}
			fs = &utils.FakeFilesystem{}
		})
		Context("starting, restarting and stopping the resource server", func() {
			It("should not fail and messages should be received on the channels", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				types.DeprecatedSockDir = fs.RootDir
				rp := mocks.ResourcePool{}
				rp.On("GetConfig").Return(fakeConf).
					On("GetResourceName").Return("fake.com").
					On("DiscoverDevices").Return(nil).
					On("GetDevices").Return(map[string]*pluginapi.Device{}).
					On("Probe").Return(true).
					On("CleanDeviceInfoFile", "fake").Return(nil)

				// Create ResourceServer with plugin watch mode disabled
				rs := mustNewResourceServer("fake", "fake", false, false, &rp).(*resourceServer)

				registrationServer := createFakeRegistrationServer(fs.RootDir,
					"fake_fake.com.fake", false, false)
				_ = os.MkdirAll(pluginapi.DevicePluginPath, 0755)

				registrationServer.start()
				defer registrationServer.stop()

				err := rs.Start()
				Expect(err).NotTo(HaveOccurred())

				err = rs.restart()
				Expect(err).NotTo(HaveOccurred())
				Eventually(rs.termSignal).WithTimeout(time.Second * 10).Should(Receive())

				go func() {
					rp.On("CleanDeviceInfoFile", "fake").Return(nil)
					err := rs.Stop()
					Expect(err).NotTo(HaveOccurred())
					rp.AssertCalled(t, "CleanDeviceInfoFile", "fake")
				}()
				Eventually(rs.termSignal).WithTimeout(time.Second * 10).Should(Receive())
				Eventually(rs.stopWatcher).WithTimeout(time.Second * 10).Should(Receive())
			})

			It("should not fail and messages should be received on the channels", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				types.SockDir = fs.RootDir

				rp := mocks.ResourcePool{}
				rp.On("GetConfig").Return(fakeConf).
					On("GetResourceName").Return("fake.com").
					On("DiscoverDevices").Return(nil).
					On("GetDevices").Return(map[string]*pluginapi.Device{}).
					On("Probe").Return(true).
					On("CleanDeviceInfoFile", "fake").Return(nil)
				// Create ResourceServer with plugin watch mode enabled
				rs := mustNewResourceServer("fake", "fake", true, false, &rp).(*resourceServer)

				registrationServer := createFakeRegistrationServer(fs.RootDir,
					"fake_fake.com.fake", false, true)
				err := rs.Start()
				Expect(err).NotTo(HaveOccurred())

				err = registrationServer.registerPlugin()
				Expect(err).NotTo(HaveOccurred())

				go func() {
					rp.On("CleanDeviceInfoFile", "fake").Return(nil)
					err := rs.Stop()
					Expect(err).NotTo(HaveOccurred())
					rp.AssertCalled(t, "CleanDeviceInfoFile", "fake")
				}()
				Eventually(rs.termSignal).WithTimeout(time.Second * 10).Should(Receive())
			})
		})
		Context("starting, watching and stopping the resource server", func() {
			It("should not fail and messages should be received on the channels", func() {
				defer fs.Use()()
				// Use faked dir as socket dir
				types.DeprecatedSockDir = fs.RootDir
				rp := mocks.ResourcePool{}
				rp.On("GetConfig").Return(fakeConf).
					On("GetResourceName").Return("fake.com").
					On("DiscoverDevices").Return(nil).
					On("GetDevices").Return(map[string]*pluginapi.Device{}).
					On("Probe").Return(true).
					On("CleanDeviceInfoFile", "fake").Return(nil)

				// Create ResourceServer with plugin watch mode disabled
				rs := mustNewResourceServer("fake", "fake", false, false, &rp).(*resourceServer)

				registrationServer := createFakeRegistrationServer(fs.RootDir,
					"fake_fake.com.fake", false, false)
				_ = os.MkdirAll(pluginapi.DevicePluginPath, 0755)

				registrationServer.start()
				defer registrationServer.stop()

				// start server to register with fake kubelet
				err := rs.Start()
				Expect(err).NotTo(HaveOccurred())

				// run socket watcher in background as in real-life
				go rs.Watch()

				// sleep 1 second to let watcher perform at least a single socket-file check
				time.Sleep(time.Second)
				err = rs.Stop()
				Expect(err).NotTo(HaveOccurred())
				Eventually(rs.termSignal).WithTimeout(time.Second * 10).Should(Receive())
			})
		})
	})

	Describe("recording the Kubelet registration", func() {
		var (
			fs         *utils.FakeFilesystem
			rp         *mocks.ResourcePool
			markerPath string
			cleanFS    func()
		)
		BeforeEach(func() {
			fs = &utils.FakeFilesystem{}
			cleanFS = fs.Use()
			// Use faked dir as socket dir
			types.SockDir = fs.RootDir
			types.DeprecatedSockDir = fs.RootDir
			markerPath = filepath.Join(fs.RootDir, "fake_fake.com.fake.registered")

			rp = &mocks.ResourcePool{}
			rp.On("GetResourceName").Return("fake.com").
				On("GetDevices").Return(map[string]*pluginapi.Device{}).
				On("Probe").Return(false).
				On("StoreDeviceInfoFile", "fake").Return(nil).
				On("CleanDeviceInfoFile", "fake").Return(nil)
		})
		AfterEach(func() {
			cleanFS()
		})
		Context("with plugin watcher enabled", func() {
			var (
				rs      *resourceServer
				kubelet *fakeRegistrationServer
			)
			BeforeEach(func() {
				srv, err := NewResourceServer("fake", "fake", true, false, rp)
				Expect(err).NotTo(HaveOccurred())
				rs = srv.(*resourceServer)
				Expect(rs.Start()).To(Succeed())
				kubelet = createFakeRegistrationServer(fs.RootDir, "fake_fake.com.fake", false, true)
			})
			AfterEach(func() {
				// Stop() already released the gRPC server.
				if rs.grpcServer != nil {
					rs.grpcServer.Stop()
				}
			})
			It("should not be recorded before Kubelet registers the plugin", func() {
				Expect(markerPath).NotTo(BeAnExistingFile())
			})
			It("should be recorded once Kubelet reports a successful registration", func() {
				Expect(kubelet.registerPlugin()).To(Succeed())
				Expect(markerPath).To(BeARegularFile())
			})
			It("should not be recorded when Kubelet reports a failed registration", func() {
				client, conn, err := kubelet.dial()
				Expect(err).NotTo(HaveOccurred())
				defer conn.Close()
				Expect(kubelet.notifyPlugin(client, false, "registration failed")).To(HaveOccurred())
				Expect(markerPath).NotTo(BeAnExistingFile())
			})
			It("should be removed when the server is stopped", func() {
				Expect(kubelet.registerPlugin()).To(Succeed())
				Expect(markerPath).To(BeARegularFile())
				Expect(rs.Stop()).To(Succeed())
				Expect(markerPath).NotTo(BeAnExistingFile())
			})
			It("should be removed when the server is restarted", func() {
				Expect(kubelet.registerPlugin()).To(Succeed())
				Expect(markerPath).To(BeARegularFile())
				Expect(rs.restart()).To(Succeed())
				Expect(markerPath).NotTo(BeAnExistingFile())
			})
		})
		Context("with plugin watcher disabled", func() {
			It("should be recorded once the plugin registered with Kubelet", func() {
				_ = os.MkdirAll(pluginapi.DevicePluginPath, 0755)
				kubelet := createFakeRegistrationServer(fs.RootDir, "fake_fake.com.fake", false, false)
				kubelet.start()
				defer kubelet.stop()

				srv, err := NewResourceServer("fake", "fake", false, false, rp)
				Expect(err).NotTo(HaveOccurred())
				rs := srv.(*resourceServer)
				Expect(rs.Start()).To(Succeed())
				defer rs.grpcServer.Stop()

				Expect(markerPath).To(BeARegularFile())
			})
		})
	})

	DescribeTable("allocating",
		func(req *pluginapi.AllocateRequest, expectedRespLength int, shouldFail bool) {
			rp := mocks.ResourcePool{}
			rp.On("GetResourceName").
				Return("fake.com").
				On("GetDeviceFiles").
				Return(map[string]string{"00:00.01": "/dev/fake"}).
				On("GetDeviceSpecs", []string{"00:00.01"}).
				Return([]*pluginapi.DeviceSpec{{ContainerPath: "/dev/fake", HostPath: "/dev/fake", Permissions: "rw"}}).
				On("GetEnvs", "fake.com", []string{"00:00.01"}).
				Return(map[string]string{"PCIDEVICE_FAKE_COM_FAKE_INFO": "{\"00:00.01\":{\"netdevice\":{\"pci\":\"00:00.01\"}}}"}, nil).
				On("GetMounts", []string{"00:00.01"}).
				Return([]*pluginapi.Mount{{ContainerPath: "/dev/fake", HostPath: "/dev/fake", ReadOnly: false}}).
				On("StoreDeviceInfoFile", "fake.com", []string{"00:00.01"}).
				Return(nil)

			rs := mustNewResourceServer("fake.com", "fake", true, false, &rp).(*resourceServer)

			resp, err := rs.Allocate(context.TODO(), req)

			Expect(resp.GetContainerResponses()).To(HaveLen(expectedRespLength))

			if shouldFail {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("allocating successfully 1 deviceID",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.01"}}},
			},
			1,
			false,
		),
		PEntry("allocating deviceID that does not exist",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.02"}}},
			},
			0,
			true,
		),
		Entry("empty AllocateRequest", &pluginapi.AllocateRequest{}, 0, false),
	)
	It("preserves CDI devices when allocations from multiple resource pools are merged", func() {
		annotations := map[string]string{}
		expectedDevices := []string{
			"openshift.io/net-pci=0000:31:0b.1",
			"openshift.io/net-pci=0000:31:0a.4",
			"openshift.io/net-pci=0000:31:10.1",
			"other.example.com/net-pci=0000:31:06.0",
		}
		pools := []struct {
			prefix, name string
			ids          []string
		}{
			{"openshift.io", "cnsbc_vfio_int_access", []string{"0000:31:0b.1", "0000:31:0a.4"}},
			{"openshift.io", "cnsbc_vfio_int_core", []string{"0000:31:10.1"}},
			{"other.example.com", "cnsbc_vfio_int_access", []string{"0000:31:06.0"}},
		}
		for _, pool := range pools {
			rp := mocks.NewResourcePool(GinkgoT())
			ids := pool.ids
			rp.On("GetResourceName").Return(pool.name)
			rp.On("GetCDIName").Return("net-pci")
			rp.On("GetEnvs", pool.prefix, ids).Return(map[string]string{}, nil)
			rp.On("StoreDeviceInfoFile", pool.prefix, ids).Return(nil)
			rs := mustNewResourceServer(pool.prefix, "fake", true, true, rp).(*resourceServer)
			resp, err := rs.Allocate(context.Background(), &pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: ids}},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.ContainerResponses).To(HaveLen(1))
			// Kubelet merges the annotation maps from all requested resource pools.
			for key, value := range resp.ContainerResponses[0].Annotations {
				annotations[key] = value
			}
		}
		_, devices, err := cdilib.ParseAnnotations(annotations)
		Expect(err).NotTo(HaveOccurred())
		Expect(devices).To(ConsistOf(expectedDevices))
	})
	DescribeTable("allocating with CDI",
		func(req *pluginapi.AllocateRequest, expectedRespLength int, shouldFail bool) {
			rp := mocks.ResourcePool{}
			rp.On("GetResourceName").
				Return("fake.com").
				On("GetDeviceFiles").
				Return(map[string]string{"00:00.01": "/dev/fake"}).
				On("GetDeviceSpecs", []string{"00:00.01"}).
				Return([]*pluginapi.DeviceSpec{{ContainerPath: "/dev/fake", HostPath: "/dev/fake", Permissions: "rw"}}).
				On("GetEnvs", "fake.com", []string{"00:00.01"}).
				Return(map[string]string{"PCIDEVICE_FAKE_COM_FAKE_INFO": "{\"00:00.01\":{\"netdevice\":{\"pci\":\"00:00.01\"}}}"}, nil).
				On("GetMounts", []string{"00:00.01"}).
				Return([]*pluginapi.Mount{{ContainerPath: "/dev/fake", HostPath: "/dev/fake", ReadOnly: false}}).
				On("GetCDIName").
				Return("fake.com").
				On("StoreDeviceInfoFile", "fake.com", []string{"00:00.01"}).
				Return(nil)

			rs := mustNewResourceServer("fake.com", "fake", true, true, &rp).(*resourceServer)

			cdi := &CDImocks.CDI{}
			cdi.On("CreateCDISpecForPool", "fake.com", &rp).Return(nil).Twice().
				On("CreateContainerAnnotations", []string{"00:00.01"}, "fake.com", "fake.com", "fake.com").
				Return(map[string]string{"00:00.01": "fake.com/net=00:00.01"}, nil)
			rs.cdi = cdi

			resp, err := rs.Allocate(context.TODO(), req)

			Expect(resp.GetContainerResponses()).To(HaveLen(expectedRespLength))

			if shouldFail {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("allocating successfully 1 deviceID",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.01"}}},
			},
			1,
			false,
		),
		PEntry("allocating deviceID that does not exist",
			&pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"00:00.02"}}},
			},
			0,
			true,
		),
		Entry("empty AllocateRequest", &pluginapi.AllocateRequest{}, 0, false),
	)
	Describe("running PreStartContainer", func() {
		It("should not fail", func() {
			rs := &resourceServer{}
			resp, err := rs.PreStartContainer(context.TODO(), nil)
			Expect(resp).NotTo(BeNil())
			Expect(err).NotTo(HaveOccurred())
		})
	})
	Describe("running GetDevicePluginOptions", func() {
		It("should not fail", func() {
			rs := &resourceServer{}
			resp, err := rs.GetDevicePluginOptions(context.TODO(), nil)
			Expect(resp).NotTo(BeNil())
			Expect(err).NotTo(HaveOccurred())
		})
	})
	Describe("ListAndWatch", func() {
		Context("when first Send call in DevicePlugin_ListAndWatch failed", func() {
			It("should fail", func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp := mocks.ResourcePool{}
				rp.On("GetResourceName").Return("fake.com").
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.01": {ID: "00:00.01", Health: "Healthy"}}).Once()

				rs := mustNewResourceServer("fake.com", "fake", true, false, &rp).(*resourceServer)
				rs.sockPath = fs.RootDir

				lwSrv := &fakeListAndWatchServer{
					resourceServer: rs,
					sendCallToFail: 1,
				}

				err := rs.ListAndWatch(&pluginapi.Empty{}, lwSrv)
				Expect(err).To(HaveOccurred())
			})
		})
		Context("when Send call in DevicePlugin_ListAndWatch breaks", func() {
			It("should receive not fail", func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp := mocks.ResourcePool{}
				rp.On("GetResourceName").Return("fake.com").
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.01": {ID: "00:00.01", Health: "Healthy"}}).Once().
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.02": {ID: "00:00.02", Health: "Healthy"}}).Once()

				rs := mustNewResourceServer("fake.com", "fake", true, false, &rp).(*resourceServer)
				rs.sockPath = fs.RootDir

				lwSrv := &fakeListAndWatchServer{
					resourceServer: rs,
					sendCallToFail: 2,
					updates:        make(chan bool),
				}

				// run ListAndWatch which will send initial update
				var err error
				go func() {
					err = rs.ListAndWatch(&pluginapi.Empty{}, lwSrv)
					// because DevicePlugin_ListAndWatch breaks...
					Expect(err).To(HaveOccurred())
				}()

				// wait for the initial update to reach ListAndWatchServer
				Eventually(lwSrv.updates).WithTimeout(time.Second * 30).Should(Receive())
				// this time it should break
				rs.updateSignal <- true
				Eventually(lwSrv.updates).WithTimeout(time.Second * 30).ShouldNot(Receive())
			})
		})

		Context("when received multiple update requests and then the term signal", func() {
			It("should receive not fail", func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp := mocks.ResourcePool{}
				rp.On("GetResourceName").Return("fake.com").
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.01": {ID: "00:00.01", Health: "Healthy"}}).Once().
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.02": {ID: "00:00.02", Health: "Healthy"}}).Once()

				rs := mustNewResourceServer("fake.com", "fake", true, false, &rp).(*resourceServer)
				rs.sockPath = fs.RootDir

				lwSrv := &fakeListAndWatchServer{
					resourceServer: rs,
					sendCallToFail: 0, // no failures on purpose
					updates:        make(chan bool),
				}

				// run ListAndWatch which will send initial update
				var err error
				go func() {
					err = rs.ListAndWatch(&pluginapi.Empty{}, lwSrv)
					Expect(err).NotTo(HaveOccurred())
				}()

				// wait for the initial update to reach ListAndWatchServer
				Eventually(lwSrv.updates).WithTimeout(time.Second * 10).Should(Receive())

				// send another set of updates and wait for the ListAndWatchServer
				rs.updateSignal <- true
				Eventually(lwSrv.updates).WithTimeout(time.Second * 10).Should(Receive())

				// finally send term signal
				rs.termSignal <- true
			})
		})
		Context("when CDI is enabled", func() {
			It("should not fail", func() {
				fs := &utils.FakeFilesystem{}
				defer fs.Use()()
				rp := mocks.ResourcePool{}
				rp.On("GetResourceName").Return("fake.com").
					On("GetDevices").Return(map[string]*pluginapi.Device{"00:00.01": {ID: "00:00.01", Health: "Healthy"}}).Twice().
					On("GetResourcePrefix").Return("fake.com").Twice()

				rs := mustNewResourceServer("fake.com", "fake", true, true, &rp).(*resourceServer)
				rs.sockPath = fs.RootDir

				cdi := &CDImocks.CDI{}
				cdi.On("CreateCDISpecForPool", "fake.com", &rp).Return(nil).Twice()
				rs.cdi = cdi

				lwSrv := &fakeListAndWatchServer{
					resourceServer: rs,
					sendCallToFail: 0, // no failures on purpose
					updates:        make(chan bool),
				}

				// run ListAndWatch which will send initial update
				var err error
				go func() {
					err = rs.ListAndWatch(&pluginapi.Empty{}, lwSrv)
					Expect(err).NotTo(HaveOccurred())
				}()

				// wait for the initial update to reach ListAndWatchServer
				Eventually(lwSrv.updates).WithTimeout(time.Second * 10).Should(Receive())

				// send another set of updates and wait for the ListAndWatchServer
				rs.updateSignal <- true
				Eventually(lwSrv.updates).WithTimeout(time.Second * 10).Should(Receive())

				// finally send term signal
				rs.termSignal <- true
			})
		})
	})
})
