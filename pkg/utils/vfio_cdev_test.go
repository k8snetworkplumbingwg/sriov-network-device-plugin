// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/unix"
)

// A harmless character device supplies node metadata without privileged mknod.
func cdevFixture() (string, string) {
	GinkgoHelper()
	root := GinkgoT().TempDir()
	pci := filepath.Join(root, "pci", "0000:af:02.0")
	host := filepath.Join(root, "host-dev")
	for _, p := range []string{filepath.Join(pci, "vfio-dev", "vfio2"), filepath.Join(host, "vfio", "devices")} {
		Expect(os.MkdirAll(p, 0755)).To(Succeed())
	}
	var stat unix.Stat_t
	Expect(unix.Stat("/dev/null", &stat)).To(Succeed())
	number := fmt.Sprintf("%d:%d\n", unix.Major(stat.Rdev), unix.Minor(stat.Rdev))
	Expect(os.WriteFile(filepath.Join(pci, "vfio-dev", "vfio2", "dev"), []byte(number), 0600)).To(Succeed())
	Expect(os.Symlink("/dev/null", filepath.Join(host, "vfio", "devices", "vfio2"))).To(Succeed())
	Expect(os.Symlink("/sys/bus/pci/drivers/vfio-pci", filepath.Join(pci, "driver"))).To(Succeed())
	return pci, host
}

var _ = Describe("VFIO cdev resolution", func() {
	It("resolves a cdev without legacy nodes and returns the canonical host path", func() {
		pci, host := cdevFixture()
		got, err := ResolveVFIOCdev(pci, host)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal("/dev/vfio/devices/vfio2"))
	})

	It("propagates unexpected errors reading the optional IOMMU group name", func() {
		pci, host := cdevFixture()
		// A directory makes the read fail even when the test runs as root.
		Expect(os.MkdirAll(filepath.Join(pci, "iommu_group", "name"), 0755)).To(Succeed())
		got, err := ResolveVFIOCdev(pci, host)
		Expect(err).To(MatchError(unix.EISDIR))
		Expect(got).To(BeEmpty())
	})

	DescribeTable("rejects an invalid cdev",
		func(change func(string, string)) {
			pci, host := cdevFixture()
			change(pci, host)
			got, err := ResolveVFIOCdev(pci, host)
			Expect(err).To(HaveOccurred())
			Expect(got).To(BeEmpty())
		},
		Entry("no IOMMU", func(p, _ string) {
			Expect(os.MkdirAll(filepath.Join(p, "iommu_group"), 0755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(p, "iommu_group/name"), []byte("vfio-noiommu\n"), 0600)).To(Succeed())
		}),
		Entry("missing sysfs identity", func(p, _ string) {
			Expect(os.Remove(filepath.Join(p, "vfio-dev/vfio2/dev"))).To(Succeed())
		}),
		Entry("missing node", func(_, h string) {
			Expect(os.Remove(filepath.Join(h, "vfio/devices/vfio2"))).To(Succeed())
		}),
		Entry("regular file", func(_, h string) {
			n := filepath.Join(h, "vfio/devices/vfio2")
			Expect(os.Remove(n)).To(Succeed())
			Expect(os.WriteFile(n, nil, 0600)).To(Succeed())
		}),
		Entry("wrong device number", func(p, _ string) {
			Expect(os.WriteFile(filepath.Join(p, "vfio-dev/vfio2/dev"), []byte("999:999"), 0600)).To(Succeed())
		}),
		Entry("malformed device number", func(p, _ string) {
			Expect(os.WriteFile(filepath.Join(p, "vfio-dev/vfio2/dev"), []byte("1:3 garbage"), 0600)).To(Succeed())
		}),
		Entry("ambiguous cdev", func(p, _ string) {
			Expect(os.Mkdir(filepath.Join(p, "vfio-dev/vfio3"), 0755)).To(Succeed())
		}),
		Entry("invalid cdev name", func(p, _ string) {
			Expect(os.Rename(filepath.Join(p, "vfio-dev/vfio2"), filepath.Join(p, "vfio-dev/vfio-not-a-number"))).To(Succeed())
		}),
		Entry("wrong driver", func(p, _ string) {
			Expect(os.Remove(filepath.Join(p, "driver"))).To(Succeed())
			Expect(os.Symlink("/sys/bus/pci/drivers/mlx5_core", filepath.Join(p, "driver"))).To(Succeed())
		}),
	)
})
