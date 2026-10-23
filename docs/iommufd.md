# Native VFIO access with IOMMUFD

A VFIO PCI function can expose two access interfaces. The legacy interface uses
`/dev/vfio/vfio` and `/dev/vfio/<group>`. The native interface uses
`/dev/vfio/devices/vfio<N>` and an IOMMUFD opened through `/dev/iommu`.
Both interfaces refer to the same PCI function. They are not separate resources.

Select one interface for each resource pool. The plugin returns only that
interface. It does not select an interface from the kernel version, hardware
model, or presence of a device node.

## Kernel requirements

Legacy pools need the existing VFIO group interface. They do not require
IOMMUFD, VFIO cdevs, or a kernel upgrade for this feature.

For native pools, upstream Linux **6.6** introduced VFIO device cdevs.
IOMMUFD itself was introduced in Linux **6.2**. Enable `CONFIG_IOMMUFD` and
`CONFIG_VFIO_DEVICE_CDEV`, and use a compatible VFIO driver and userspace consumer.
The plugin checks the required interfaces at runtime.
Distribution backports and kernel configuration can change which interfaces exist.

See the [Linux VFIO cdev documentation](https://docs.kernel.org/driver-api/vfio.html#vfio-device-cdev),
[Linux 6.6 VFIO configuration](https://github.com/torvalds/linux/blob/v6.6/drivers/vfio/Kconfig),
and [QEMU IOMMUFD documentation](https://www.qemu.org/docs/master/devel/vfio-iommufd.html).

## Configuration

For resources backed by devices bound to `vfio-pci`, set `vfioMode` inside
the PCI selectors to choose the VFIO interface used for allocation. An omitted
or empty value uses the legacy interface. Existing legacy configurations do not
need to change.

All selectors in one resource pool must use the same effective mode. For example,
a native selector and a selector with no mode are rejected together. A workload
requests a resource name and cannot choose which selector supplies its device.
Use separate resource names for legacy and native allocations.

| Field | Default | Effect |
| --- | --- | --- |
| `vfioMode` | `legacy` | Accepts `legacy` or `iommufd`. An omitted or empty value keeps legacy behavior. |

Example for a VMM that runs inside the allocated container and opens its own
IOMMUFD:

```json
{
  "resourceList": [
    {
      "resourceName": "vfio_native",
      "resourcePrefix": "example.com",
      "selectors": [
        {
          "drivers": ["vfio-pci"],
          "vfioMode": "iommufd",
          "pciAddresses": ["0000:03:00.1", "0000:03:00.2"]
        }
      ]
    }
  ]
}
```

Replace the PCI addresses with the functions reserved for this pool. Native mode
supports PCI network and accelerator pools. Each selector must specify only the
`vfio-pci` driver. Host RDMA, vDPA, auxiliary devices, and no-IOMMU devices are
not supported in this mode.

Native allocations always expose the selected cdev and `/dev/iommu`. A runtime
can open its own IOMMUFD or receive one from a management process. Exposing the
control node does not replace external file-descriptor setup. The plugin does
not create, pass, or share an IOMMUFD file descriptor.

Kata and KubeVirt deployments must select the mode supported by their complete
runtime stack. A cdev on the node does not prove that the runtime can use it.
An existing legacy deployment can keep its configuration unchanged.

## Access to host device nodes

Native mode checks device-node identity before allocation. Mount host `/dev` at
`/dev` in the **device-plugin container** so it can inspect the host nodes:

```yaml
# Add to the device-plugin container. Retain its existing mounts.
volumeMounts:
  - name: host-dev
    mountPath: /dev
    readOnly: true
# Add to the pod's volumes.
volumes:
  - name: host-dev
    hostPath:
      path: /dev
      type: Directory
```

This is an inspection mount for the plugin. It does not expose all host devices
to the workload. Allocation supplies only the nodes required by the selected
mode to the requesting workload container. Allocation does not give the plugin
itself access to host nodes.

Keep the existing host sysfs access. The plugin uses
`/sys/bus/pci/devices/<BDF>/vfio-dev` and `/sys/class/misc/iommu/dev` to check
device numbers. No new mount is required for pools that use the default legacy
mode.

## Allocation and failure behavior

The plugin checks that the selected PCI function is still bound to `vfio-pci`.
It resolves exactly one cdev from that function's sysfs entry. It checks that
the device node is a character device and that its major and minor numbers match
sysfs. It also checks the IOMMU control node. The IOMMU group name is optional.
If the name is present, the plugin rejects `vfio-noiommu`. A read error other
than a missing name fails validation.

A missing, ambiguous, or mismatched native node makes the device unhealthy.
Periodic health checks can restore its health after the node is repaired at the
same path. If rebinding changes the resolved cdev path, the device stays unhealthy.
Drain affected workloads and restart the plugin to discover the new mapping.
This rule keeps metadata and injected nodes consistent during an allocation.
Allocation checks the nodes again and returns an error on failure. It returns no
partial response and never falls back to the legacy interface. The checks do not
open a device or take DMA ownership. They cannot prove that a later runtime bind
will succeed, or prevent a device change after allocation.

For multiple native devices, direct allocation includes `/dev/iommu` once.
The `PCIDEVICE_*_INFO` VFIO section contains `mode: iommufd`,
`cdev-mount`, and `iommu-mount`. Native metadata contains no
legacy `mount` or `dev-mount` keys. Legacy metadata keeps its existing format.

## CDI allocation

The same pool settings apply when CDI is enabled. CDI entries contain only the
selected interface, including `/dev/iommu` for native mode. The
allocation response references CDI entries instead of also returning direct
device nodes.

Native CDI generation validates current device access. An unavailable native
device is omitted so that other devices in its pool remain usable. Before a
native allocation returns CDI annotations, the plugin refreshes the pool's CDI
file and requires every requested device to be present. A repaired device can
therefore be allocated before the next periodic health probe. A failed validation
or CDI write fails the allocation. Refreshes for one resource server are serialized.

## Coexistence and migration

Use separate resource names and disjoint PCI functions for legacy and native
pools on the same node. The plugin's existing pool selection prevents one PCI
function from appearing in more than one pool within one plugin instance. Do
not expose the same functions through independent plugin instances.

IOMMU groups remain a hardware isolation boundary. A cdev does not make devices
in a shared group independently assignable to unrelated guests. Keep each
allocated function isolated, or arrange ownership of the full group in the
runtime. This feature does not add group-aware scheduling.

Drain workloads before changing a pool's mode or rebinding its devices. A new
resource name is recommended when migrating consumers. Qualify the kernel,
container runtime, VMM, security policy, and application together before moving
production workloads. Platform family names alone do not determine support.

## Validation

Unit tests use temporary sysfs fixtures and harmless character-device metadata.
They cover configuration, cdev identity, cdev-only hosts, native provider
selection, control-node injection, metadata, allocation failure, and health
changes. CDI tests cover unavailable devices, recovery before a health probe,
write failures, and rejection of stale allocations. They also check OCI device
injection for multiple native devices and composition with another CDI provider
that supplies the control node. These fixture tests do not qualify a complete
Kata or KubeVirt deployment. They do not open VFIO or IOMMU devices.

Before deployment, test both an existing legacy workload and a native workload
on the intended host. Confirm that the native workload can bind the device,
map DMA, perform network I/O, and release the device. Repeat with missing nodes,
multiple allocated VFs, and the intended Kata or KubeVirt configuration.
