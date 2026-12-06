# Native download settings and parallel transfers

Download operations capture proxy mode, host, port, connection count and rate
limit from the saved application settings. Catalog metadata, native firmware,
host components and runtime downloads use the same transport policy. The proxy
test uses the same selector as actual downloads.

- Direct mode ignores stored proxy addresses and environment proxies.
- Manual mode resolves the host and port fields, supports HTTP/HTTPS/SOCKS5, and
  retains credentials supplied by the secret store.
- System mode uses configured HTTP proxy environment variables. On Windows,
  without those variables, it reads the user's WinHTTP/Internet proxy settings,
  including proxy bypass rules and PAC/WPAD configuration. PAC resolution has
  bounded WinHTTP timeouts and does not enable automatic credential logon.

Application downloads use 1–8 connections, defaulting to four. A range probe
establishes the file size and a strong ETag or Last-Modified identity. Each 8 MiB
range request carries If-Range and validates the exact response interval, size
and entity identity. Each failed chunk retries up to two times. Sources without
range support or a usable identity fall back to one sequential stream.

Workers stream into separate temporary chunk files using bounded buffers. A
batch contains at most eight chunks. Complete chunks are synced and hashed before
their receipts are saved. Successful batches append in order to the main partial
file, which always contains a contiguous prefix. Cancellation preserves completed
chunks; a retry verifies and reuses them. Changing the connection count to one
continues from the contiguous prefix. Source changes invalidate the checkpoint.
The configured rate limit is shared by all workers of one file transfer.

Completion retains the existing verification rules: native executable packages
require their pinned SHA-256; Apple firmware without a published digest records
an observed local digest and separately validates model/version/build metadata.

## Validation, 2026-12-06

- `store`, `nativecomponents`, `nativeios`, `runtimeui` and `service` tests passed
  with the race detector; `go vet` passed for the same five packages.
- Tests observed four simultaneous HTTP range requests, retained completed chunks
  across a failed batch, rejected changed source identities and malformed ranges,
  and verified serial fallback and the configured manual/direct proxy routes.
- An actual Apple CDN transfer with four connections was interrupted twice. The
  first retained a 3,145,728-byte contiguous prefix; the second resumed that prefix
  and retained 6,291,456 bytes. The partial file was never published as complete.
  The test used 256 KiB chunks to keep the transfer small and finished in 1.01 s.
- The store test executable cross-compiled for Windows amd64. Windows system
  proxy/PAC behavior still requires execution on that host. Two existing native
  catalog integration tests require amd64 and were skipped on this arm64 host.
