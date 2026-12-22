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

This example configures a network pool for a VMM that opens its own IOMMUFD
inside the allocated container.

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

Replace the PCI addresses with the functions reserved for this pool. The example
uses the default `netDevice` type. For an accelerator pool, also set
`"deviceType": "accelerator"` next to `resourceName`. The plugin filters devices
by PCI class before it applies the selectors.

Each native selector must specify only the `vfio-pci` driver. Native mode
does not support host RDMA, vDPA, auxiliary devices, or no-IOMMU devices.

Native allocations always expose the selected cdev and `/dev/iommu`. A runtime
can open its own IOMMUFD or receive one from a management process. Exposing the
control node does not replace external file-descriptor setup. The plugin does
not create, pass, or share an IOMMUFD file descriptor.

Kata and KubeVirt deployments must select the mode supported by their complete
runtime stack. A cdev on the node does not prove that the runtime can use it.
An existing legacy deployment can keep its configuration unchanged.

## Access to host device nodes

Legacy-only deployments can use the default DaemonSet unchanged. For native
pools, mount host `/dev` read-only at `/host/dev` in the **device-plugin
container**. This leaves the container's own `/dev` in place. The plugin can
inspect the host device tree, so limit this mount to deployments that need it.

Use the [native VFIO patch](../deployments/iommufd/host-dev-patch.yaml) with the
[standard DaemonSet](../deployments/sriovdp-daemonset.yaml) or the
[CDI DaemonSet](../deployments/cdi/sriovdp-daemonset.yaml). For example, in a
copy of the repository, save this as `kustomization.yaml` at the repository root
and run `kubectl kustomize .` to inspect the result.

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - deployments/sriovdp-daemonset.yaml
patches:
  - path: deployments/iommufd/host-dev-patch.yaml
```

For CDI, use `deployments/cdi/sriovdp-daemonset.yaml` as the resource.
The patch adds the inspection mount only. Set `vfioMode` in the PCI selectors
to select the allocation interface.

Keep the existing host `/sys` mount. The plugin checks device numbers against
`/sys/bus/pci/devices/<BDF>/vfio-dev` and `/sys/class/misc/iommu/dev`. If startup
logs report an inspection failure, check that the plugin can see
`/host/dev/vfio/devices` and `/host/dev/iommu` and verify host kernel support.
The plugin continues to probe the devices so that they can recover.

Allocation, CDI entries and metadata use the canonical paths under `/dev`.
A native allocation gives the workload access to the selected cdev and
`/dev/iommu`. It does not mount the host device tree into the workload.

## Allocation and failure behavior

For **all pools, including legacy pools**, `Allocate` fails the entire request
if the pool does not contain a requested ID or a provider returns a device
specification error. Previously, specification generation could skip an
unknown ID. Valid legacy allocations are unchanged.

For **native pools**, the plugin checks that the selected PCI function is still
bound to `vfio-pci`. It resolves exactly one cdev from that function's sysfs
entry. It checks that the node is a character device and that its major and
minor numbers match sysfs. It also checks the IOMMU control node.

The IOMMU group name is optional.
If the name is present, the plugin rejects `vfio-noiommu`. A read error other
than a missing name fails validation.

A missing, ambiguous, or mismatched native node makes the device unhealthy.
A later health check can restore the device to healthy if the expected identity
returns at the same path. If a driver rebind changes the cdev from `vfio2` to
`vfio7`, the plugin keeps the device unhealthy while that new mapping persists.
Drain affected workloads and restart the plugin to discover the new mapping.

The initial probe and allocation validate the cdev path. Metadata reads use
the validated path so that the metadata and injected nodes agree. Allocation
never falls back to the legacy interface. The checks do not open a device or
take DMA ownership. They cannot guarantee that a later runtime bind will
succeed or prevent a device change after allocation.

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
