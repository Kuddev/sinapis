# F12: host security boundaries

A Windows engine receives a restricted primary token before process creation:
maximum privileges are removed and the Administrators group is deny-only. The
daemon binds the process to a kill-on-close Job Object. The launcher window may
close while its daemon keeps running; a lost daemon owner terminates the engine.
The native Windows test starts a real child and verifies its privilege list and deny-only group.

Network credentials are stored through go-keyring v0.2.6: Windows Credential
Manager (OS-protected storage), macOS Keychain and Linux Secret Service. The Go
Secret Service client uses the same D-Bus service as libsecret without linking
C into the launcher. macOS writes the secret through stdin to security's
interactive mode; it is not placed in process arguments. Secrets are bounded to
2048 bytes so all three platform interfaces accept the same contract. Proxy
connectivity tests resolve a saved credential for the matching redacted endpoint.

Settings contain opaque random references and endpoint URLs with credentials
removed. Backend calls resolve credentials only when needed. UI/API snapshots
and diagnostics do not return the resolved values. Saving an unrelated setting
preserves the existing reference; removing the endpoint deletes it. Existing
plaintext credential fields migrate to the OS store before being loaded. If the
store is unavailable, a new secret is not written as plaintext fallback.

The scoped gRPC tokens in F1 remain in process memory. Remote API is disabled.
Plugins are not loadable yet; future WASM admission must verify F11 signatures,
use wazero capability imports and deny undeclared host access. AppContainer,
Linux engine sandbox policy and the plugin runtime are still platform work.

Credential-flow tests inject an isolated store and cover redaction, preservation,
removal and failure without plaintext writes. Native credential-service behavior
requires a configured host keychain; it is not inferred from those injected tests.
