# Foundation implementation status

The approved requirements are `docs/spec/06-foundations.md`. This index records
implemented behavior and the remaining runtime integration, rather than treating
an interface declaration as an enabled capability.

| Baseline | Implemented | Remaining integration |
| --- | --- | --- |
| [F1 API](F1-unified-api.md) | Scoped gRPC services; desktop/CLI use daemon; local OS-user transport; audit; protobuf JSON | Remote TLS pairing, idempotent mutation replay, MCP UI scope escalation |
| [F2 events](F2-event-stream.md) | 65,536-entry ring; exclusive cursors; task/audit journal; restart gaps; UI subscription | Active metrics, semantic UI and guest notification producers |
| [F3 packages](F3-vm-package.md) | UUIDv7; vm.toml v1; atomic writes; migration/backup; locks; snapshot/app metadata | Engine-owned disk overlays and snapshot operations |
| [F4 CAS](F4-content-store.md) | Full-hash paths; legacy migration; references; guarded removal/GC; verified offline import | Provisioning/clone integration for immutable base disks; measured mirror ordering |
| [F5 recipes](F5-recipes.md) | recipe.v1 DAG validation; pinned definitions; durable checkpoints and resume | Signed OTA source, all native iOS step drivers and user-action acknowledgements |
| [F6 engines](F6-engine-capabilities.md) | Single capability authority; state-gated operations; bounded manifest reads | Version-negotiated extension RPC and crash dumps |
| [F7 frames/input](F7-frame-input-bus.md) | C/Go shared triple buffer; pinned readers; scale/FPS demand; input schema/validation | Renderer publishing, engine input injection, GPU texture handles, embedded console |
| [F8 agent](F8-agent-protocol.md) | Bounded protobuf framing; handshake/capability negotiation; cancellation; vphoned adapter | Native iOS agent and installation/update; semantic UI extraction |
| [F9 snapshots](F9-snapshot-restore.md) | Versioned tree; live pause/resume; Windows shared guest RAM; GPU restore design | GPU/vsock migration, full save/restore and CoW forks |
| [F10 resources](F10-resource-admission.md) | Memory admission with 2 GiB headroom and explicit force; pressure-policy tests | OS CPU/QoS allocation, active pressure monitor, WSL configuration inspection, device pool |
| [F11 signing](F11-signed-components.md) | Root-authorized release keys; component/channel signatures; expiry/revision validation | Production trust root/CDN, persisted revision floors, A/B activation and patch updates |
| [F12 security](F12-security.md) | OS credential service; no plaintext fallback; restricted Windows token and Job Object | AppContainer/Linux sandbox policy; signed wazero plugin host |

Native iOS restore now has a standalone C core and a Go process adapter. The
Linux build passes source/argument and virtual-USB protocol checks. Windows
build and launch results are recorded separately in `docs/validation.md`.
Complete iOS firmware patching, restore/guest setup, Windows PV renderer integration
and an observed iOS main screen are still required for the native iOS milestone.
