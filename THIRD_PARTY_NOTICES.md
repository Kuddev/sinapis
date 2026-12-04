# Third-party notices

Sinapis currently contains no Apple guest images, firmware, ROMs or preinstalled VM.
External virtualization runtimes are not included in the portable launcher archive.

Source dependencies are pinned in `go.mod`, checked by `go.sum`, and vendored
without modifications so the private Mujica repository is not required during CI.

| Component | License / notice location |
| --- | --- |
| Mujica UI, based on Viva | `vendor/github.com/Kuddev/mujica-ui/LICENSE` and `NOTICE`; complete upstream third-party text in `third_party/mujica/THIRD_PARTY_NOTICES.md` |
| purego | `vendor/github.com/ebitengine/purego/LICENSE` |
| go-winio | `vendor/github.com/Microsoft/go-winio/LICENSE` |
| go-toml/v2 | `vendor/github.com/pelletier/go-toml/v2/LICENSE` |
| Go x/sys | `vendor/golang.org/x/sys/LICENSE` and `PATENTS` |
| gRPC / Protocol Buffers | `vendor/google.golang.org/grpc/LICENSE`, `vendor/google.golang.org/protobuf/LICENSE` and generated RPC notices |
| Go x/net and x/text | Respective `vendor/golang.org/x/{net,text}/LICENSE` and `PATENTS` |
| go-keyring / Secret Service / Windows credentials | `vendor/github.com/zalando/go-keyring/LICENSE`, `vendor/github.com/godbus/dbus/v5/LICENSE`, `vendor/github.com/danieljoos/wincred/LICENSE` |
| shellescape | `vendor/al.essio.dev/pkg/shellescape/LICENSE` |
| howett.net/plist | `vendor/howett.net/plist/LICENSE` |
| Lucide subset | `assets/icons/LICENSE`; original SVGs and provenance in `assets/icons/` |

Portable archives include these license and notice files under `licenses/`.
The Go runtime license and patent grant are retained in `third_party/go/`
and included in the portable archives under `licenses/go/`.
