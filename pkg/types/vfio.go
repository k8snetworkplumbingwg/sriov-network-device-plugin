// Copyright 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package types

import "fmt"

const (
	// VFIOPCIDriver is the driver required by native PCI VFIO.
	VFIOPCIDriver = "vfio-pci"
	// VFIOModeLegacy selects the VFIO group/container interface.
	VFIOModeLegacy = "legacy"
	// VFIOModeIOMMUFD selects the native VFIO cdev interface.
	VFIOModeIOMMUFD = "iommufd"
)

// ValidateVFIOConfig validates PCI selectors and derives one allocation mode for the pool.
// Call this after parsing selectors and before creating devices or resource pools.
func (rc *ResourceConfig) ValidateVFIOConfig() error {
	mode := VFIOModeLegacy
	for i, selector := range rc.SelectorObjs {
		selected, err := vfioSelectorMode(selector)
		if err != nil {
			return fmt.Errorf("selector %d: %w", i, err)
		}
		if i > 0 && selected != mode {
			return fmt.Errorf("selectors in one resource pool must use the same effective vfioMode")
		}
		mode = selected
	}
	rc.VFIOMode = mode
	return nil
}

func vfioSelectorMode(selector interface{}) (string, error) {
	var mode string
	var drivers []string
	var incompatible bool
	switch s := selector.(type) {
	case *NetDeviceSelectors:
		if s == nil {
			return "", fmt.Errorf("nil PCI network selector")
		}
		mode, drivers = s.VFIOMode, s.Drivers
		incompatible = s.IsRdma || s.VdpaType != ""
	case *AccelDeviceSelectors:
		if s == nil {
			return "", fmt.Errorf("nil PCI accelerator selector")
		}
		mode, drivers = s.VFIOMode, s.Drivers
	case *AuxNetDeviceSelectors:
		// Auxiliary devices have no PCI VFIO mode setting.
		return VFIOModeLegacy, nil
	default:
		return "", fmt.Errorf("unsupported VFIO selector type %T", selector)
	}
	switch mode {
	case "", VFIOModeLegacy:
		return VFIOModeLegacy, nil
	case VFIOModeIOMMUFD:
		if incompatible {
			return "", fmt.Errorf("native VFIO cannot expose host RDMA or vDPA devices")
		}
		if len(drivers) != 1 || drivers[0] != VFIOPCIDriver {
			return "", fmt.Errorf("native VFIO selectors must specify only the vfio-pci driver")
		}
		return mode, nil
	default:
		return "", fmt.Errorf("unsupported vfioMode %q", mode)
	}
}
