# F7: shared frame and input contract

The segment name is `sinapis-frames-<UUIDv7>-<display>` and its version-1 ABI is
`engine/include/sinapis_frames.h`. The header is 4096 bytes, followed by three
BGRA8 buffers. Rows align to 64 bytes. Dimensions are immutable for a mapping;
a resolution change creates a new segment. Header integers use little endian.
The 64-bit sequence and slot/read-state words are naturally aligned atomics.

A single C/Rust producer claims a free slot, writes pixels, timestamp and up to
16 dirty rectangles, then publishes it with release ordering. Readers atomically
pin the published slot and validate its sequence. Their pixel slice points at
the OS mapping; no full-frame copy or guest RAM allocation occurs in Go.
A reader must release its lease before the producer can reuse that slot. If all
slots are pinned, the producer skips a frame. A mapping cannot close while a
reader holds a lease. This avoids the data races of a seqlock over mutable pixels.

Full-resolution Apple-PV readback writes directly into the exclusive slot
using its validated pitch. The producer ignores alpha when finding the first
and last changed rows, normalizes published pixels to opaque BGRA, and skips
unchanged frames. Console copies finish before releasing the write lease.
Scaled frames use a reusable full-resolution buffer and a box filter.

Subscriptions declare FPS (range 1–240) and scale (1, 1/2, 1/4). The daemon
fills omitted rates from the VM panel setting (default 60 Hz); lower-level
framebus callers that omit FPS retain the transport default of 120.
The owner calculates demand independently per scale; no subscribers means no
producer work. Subscriber disconnects belong to the owner, so crashed clients
cannot leave an incremented shared counter behind. CPU shared mapping works via
mmap on Unix and file mappings on Windows. GPU texture handle sharing remains a
separate capability and is not advertised by this transport.

Input uses the versioned agent InputEvent protobuf: normalized coordinates,
USB HID keys and UTF-8 text. `agentproto.ValidateInput` validates the shared
human/AI input contract before engine dispatch.

Validation uses a separately compiled C producer and a Go mmap reader. It covers
ABI layout, zero-subscriber behavior, timestamps/dirty rectangles, three pinned
frames, bounded frame dropping, slot reuse and refused unmapping while pinned.
These synthetic pixels validate transport; they are not an iOS screen.
