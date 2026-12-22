# SR-IOV Network Device Plugin Health Checks

## Overview

The daemon answers two probe requests over a Unix socket:

- **Liveness**: the daemon process is running and its socket server responds.
- **Readiness**: every configured resource server has reported its devices
  and at least one device is healthy. A node with no configured resource
  servers is ready, because it has nothing to manage. Readiness is a signal
  only. Kubernetes does not use it to schedule pods that request SR-IOV
  resources. It appears as the pod `Ready` condition, and operators can alert
  on it.

## Command Line

```bash
sriovdp health liveness
# OK: daemon is alive                        (exit 0)

sriovdp health readiness
# OK: ready (5/8 devices healthy)            (exit 0)
# NOT READY: 0/5 devices healthy             (exit 1)

sriovdp health -healthcheck-socket-dir=/var/run readiness
# Flags must come before the check type.
```

Exit codes:

| Code | Meaning                                              |
|------|------------------------------------------------------|
| 0    | Check passed                                         |
| 1    | Readiness failed: a server did not report, or no device is healthy |
| 2    | Error: socket, timeout, invalid response, bad flags  |

The client prints the healthy and total counts but not the cause: a missing
server snapshot and a fully unhealthy device pool both report not ready with
exit 1. See "Not ready" below for diagnosis.

The client uses a single 1 second budget for the whole exchange. The probe
timeout in the DaemonSet is 2 seconds, so the client reports its own error
before kubelet kills the probe.

## Socket

Default path: `/tmp/sriovdp.sock`. Override with the
`SRIOV_HEALTHCHECK_SOCKET_DIR` environment variable or the
`-healthcheck-socket-dir` flag.

In Kubernetes, use the environment variable in the container `env`. The
shipped images start through `/entrypoint.sh`, which rejects unknown
arguments, so adding `-healthcheck-socket-dir` to the container `args` makes
the pod fail at start. The daemon inherits the variable, and the exec probes
run in the same container, so they read it too. The flag is only usable when
running the binary directly, outside the shipped pods.

Security notes:

- The daemon refuses to listen in a directory that other users or groups can
  write to, unless the sticky bit is set. `/tmp` is sticky, so the default
  works.
- The sticky bit alone is not enough: the owner of a sticky directory can
  still remove the socket and replace it. The daemon therefore also refuses a
  directory owned by an untrusted user. Only root or the daemon's own user is
  accepted, and the parent directories must be trusted in the same way.
- In Kubernetes, `/tmp` is an `emptyDir` volume, which is private to the pod.
  Keep it that way. Do not mount a shared host directory at `/tmp`.
- Outside a pod, prefer a directory owned by root or the daemon user, mode
  `0750`, for example `/var/run/sriovdp`.

## Protocol

Each connection carries one JSON request and one JSON response.

Liveness:

```json
{"check":"liveness"}  ->  {"status":"alive"}
```

Readiness:

```json
{"check":"readiness"}  ->  {"ready":true,"healthy_count":5,"total_count":8,"healthy_servers":2}
```

Fields:

- `ready`: true when the daemon has no configured resource servers, or when
  every configured server has reported its devices and `healthy_count` is
  greater than zero.
- `healthy_count`: devices marked healthy, across all resource servers.
- `total_count`: all devices, across all resource servers.
- `healthy_servers`: resource servers with at least one healthy device.

Manual check with netcat:

```bash
echo '{"check":"readiness"}' | nc -U /tmp/sriovdp.sock
```

## Device Health

Each resource server probes its devices every 20 seconds. This interval is
fixed in the code. It is not a command line option.

A device is healthy when:

- PCI devices (net and accelerator): `/sys/bus/pci/devices/<addr>` exists and
  a driver is bound (`driver` link present).
- Auxiliary devices: `/sys/bus/auxiliary/devices/<name>` exists and a driver
  is bound.

Link state is reported to the daemon log at verbosity 4 when a PCI device's
link is down. It does not change the health result, because a port without
carrier can still be allocated to a pod. VF state is not checked.
Auxiliary devices do not report link state.

## Kubernetes Probes

The DaemonSets in `deployments/` set these probes:

| Probe     | initialDelay | period | timeout | failureThreshold |
|-----------|-------------:|-------:|--------:|-----------------:|
| startup   | 0 s          | 5 s    | 2 s     | 30               |
| liveness  | 10 s         | 10 s   | 2 s     | 3                |
| readiness | 30 s         | 30 s   | 2 s     | 3                |

Startup allows about 150 seconds for the daemon to start. Liveness restarts
the container after about 30 seconds without a response. Readiness marks the
pod unready after about 90 seconds with no healthy devices, or while a
configured resource server has not reported its devices.

Readiness does not affect scheduling of SR-IOV workloads. Use it for
monitoring and alerts.

## Limiting Scheduling to SR-IOV Nodes

The DaemonSets schedule onto every node by default. A node with no matching
hardware runs the daemon with no devices. Readiness reports ready in that
case, so the pod does not block updates, but running the daemon on such a
node is still wasted work. Restricting scheduling to nodes that have SR-IOV
hardware is optional, so the manifests have no dependency on Node Feature
Discovery (NFD).

Option 1: use an existing label. Label your SR-IOV nodes yourself:

```bash
kubectl label node <node> sriov.example.com/capable=true
```

Then uncomment and edit the `nodeSelector` in the DaemonSet:

```yaml
nodeSelector:
  sriov.example.com/capable: "true"
```

Option 2: use NFD. NFD sets `feature.node.kubernetes.io/network-sriov.capable=true`
on nodes whose physical NIC reports `sriov_totalvfs > 0`. Install NFD, then use:

```yaml
nodeSelector:
  feature.node.kubernetes.io/network-sriov.capable: "true"
```

Only enable a selector on a cluster where the label is set on the nodes that
should run the daemon. Otherwise the DaemonSet runs on no nodes.

## Troubleshooting

### Socket not found

```
Error: failed to connect to socket /tmp/sriovdp.sock: no such file or directory
```

- The daemon is not running, or it is using a different socket directory.
- Check the directory the daemon was started with.

### Socket directory rejected

```
socket directory /x is group- or world-writable without the sticky bit
socket directory /x is owned by uid 1000, expected root or uid 0
```

Use a directory that is private to the daemon user and owned by root or the
daemon itself. The sticky bit makes a shared directory like `/tmp` safe
against file replacement by other users, but the owner must still be
trusted; do not point the daemon at a directory owned by someone else. The
daemon checks only the socket directory itself, not its parents: every
parent directory must also be trusted, or a user who can write there can
swap the whole directory and spoof probe answers.

### Not ready

```
NOT READY: 0/5 devices healthy
```

Readiness fails for two reasons: no device is healthy, or a configured
resource server has not reported its devices.

- No VFs exist: check `/sys/class/net/*/device/sriov_numvfs`.
- No driver is bound: check `ls /sys/bus/pci/devices/<addr>/driver`.
- A server never reported: check the daemon log.

Readiness cannot detect an empty configuration. If every selector in
`/etc/pcidp/config.json` matches no devices, the daemon creates no resource
servers, and readiness reports ready because there is nothing to manage.
The daemon log shows `no devices in device pool, skipping creating resource
server` for each skipped resource. Verify that expectation in the log or in
the `total_count` of the readiness reply.

### Daemon unresponsive

```
Error: failed to read response: i/o timeout
```

- Check the daemon log with `journalctl` or `kubectl logs`.
- Run the daemon with `-v=4` to see probe activity.

## Verification

The unit tests cover the protocol, socket directory checks, and the probe
helpers. The DaemonSet probe values are checked by the test in
`cmd/sriovdp/manifests_test.go`.
