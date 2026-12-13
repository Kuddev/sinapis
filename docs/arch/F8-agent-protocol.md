# F8: sinapis.agent.v1

The frozen protobuf envelope is in `api/sinapis/agent/v1/agent.proto`.
Messages have a four-byte little-endian length, followed by at most 1 MiB of
protobuf. The first message must be a version-1 handshake naming the OS and
capabilities. The default vsock port is 6201. Port 1339 remains the legacy
vphoned transport. TCP fallback requires a token; it is never silently anonymous.

The host session supports at most 64 concurrent requests with monotonically
increasing IDs. One reader dispatches responses and notifications; one writer
serializes frames. Malformed frames, unsolicited responses and notification
backpressure close the session. Cancellation also closes it, preventing a late
reply from being interpreted as a later operation. Calls are rejected locally
when the negotiated handshake does not advertise the capability.

`Vphoned` implements the same host Device interface for health, shutdown and app
operations. Its payloads retain the legacy JSON representation. It advertises no
semantic tree or unsupported input operation. Native agent requests retain the
protobuf envelope and can define versioned method payloads independently.

The input contract carries normalized touch/pointer coordinates, USB HID keys,
UTF-8 text, scroll, gamepad and sensor events. Validation rejects out-of-range
coordinates, NaN/infinity, invalid UTF-8 and unknown event variants before an
engine sees them. Native iOS agent installation and semantic UI extraction are
separate capabilities and are not enabled by framing support.

## Native agent calls

Use a vsock stream or send an HTTP/1.1 GET to `/v1/agent` on an explicit
loopback port with `Authorization: Bearer <token>`, `Connection: Upgrade` and
`Upgrade: sinapis.agent.v1`. HTTP 101 starts the same framed stream. The
request token is also required on each TCP envelope. Check the expected guest
OS before sending any RPC. The handshake supplies the agent version.

| Capability | Request payload | Successful response payload |
| --- | --- | --- |
| `health` | empty | literal `ok` |
| `system.shutdown` | empty | empty or literal `ok` acknowledges the request |
| `system.version` | empty | JSON `{"version":"26.0","build":"25A354"}` with optional build |
| `display.info` | empty | JSON `{"width":1920,"height":1080}` in pixels |
| `display.screenshot` | JSON `{"max_dimension":4096}` (1–4096) | JSON `mime_type` (PNG or JPEG), `width`, `height`, `bytes` (up to 32 MiB), and either base64 `data` or a session-local `path` under `captures/` for `files.read` |
| `apps.launch` | JSON `{"id":"org.example.Editor"}` | JSON `{"pid":42}` for a started process |

`files.write` and `files.read` use JSON blocks. Each request carries a random
session-local `transfer` ID, a slash-separated `path` relative to the guest
exchange directory and an absolute byte `offset` starting at zero. The agent
must confine access to this directory, bind each ID to one path and direction,
and discard abandoned staging files on timeout or disconnect.

Each content block carries 1–262144 bytes as base64 `data`. Writes return
the next offset. Reads return the requested offset and content. An extra
block with no content carries the lowercase hex `sha256` of the entire file
and the final size as its offset. The agent checks this block before committing
a write and echoes the digest and final offset. On reads the host verifies
this block before publishing the destination.

## Guest service

Run `sinapis-agent` inside the guest. The default listener accepts only
host CID 2 on vsock port 6201. For local development use
`sinapis-agent --http 127.0.0.1:6201` with `SINAPIS_AGENT_TOKEN` set by the
service manager. The private exchange directory defaults to
`~/SinapisExchange`. Uploads create new files only. Large screen captures
are read once from the requesting session.

Run the macOS bridge in the logged-in user's GUI session with Screen Recording
permission. Launch uses a registered bundle identifier. Enable
`--allow-shutdown` only for an account authorized to request shutdown.
The Linux test service advertises version, health and file transfers.
