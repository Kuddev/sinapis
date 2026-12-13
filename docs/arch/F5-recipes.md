# F5: recipe.v1 and durable checkpoints

Provisioning records embed the exact `recipe.v1` definition and its SHA-256.
Definitions name host OS/architecture, engine compatibility bounds, minimum
resources and a dependency graph. The graph is validated and topologically
ordered before a task is created. Duplicate IDs, missing dependencies, cycles
and unknown step types are rejected.

Step types are download, verify, extract, engine.run, guest.wait, user.action and
snapshot. engine.run names an implemented engine operation; it does not contain
shell source. The existing native creation tasks now use this definition.
Every step's running and completed state is persisted around execution. Resuming
uses the embedded definition, so a later recipe update cannot reinterpret an
existing checkpoint. The definition hash and dependency completion order are
checked when the task is loaded. Older records receive their original built-in
step definition without changing already-completed step IDs.

Signed OTA metadata uses the F11 verifier. The production key/CDN configuration
and installer are not enabled yet; the embedded recipes are the current source.
Drivers must validate existing outputs when retried and return ErrWaiting for a
missing runtime capability. The task cannot turn that response into completion.

Tests cover interruption/resume, observer ownership, persisted definition
integrity, topological order, cyclic graphs and incompatible host/resources.
