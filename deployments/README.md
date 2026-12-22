## Sample K8s deployment files
This directory contains sample yaml files to deploy workloads with SRIOV resources in Kubernetes using sriov-device-plugin.

For native VFIO pools, use the [host device inspection patch](iommufd/host-dev-patch.yaml)
with the standard or CDI DaemonSet. See the [IOMMUFD deployment guide](../docs/iommufd.md#access-to-host-device-nodes).
Legacy-only deployments do not need the patch.
