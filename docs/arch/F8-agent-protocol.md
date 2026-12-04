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
