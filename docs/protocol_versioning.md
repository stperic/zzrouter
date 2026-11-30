# Cluster protocol compatibility

The current cluster protocol and its minimum are defined once, in
[protocol.go](../pkg/version/protocol.go); a node reports them as
`cluster_protocol` and `min_cluster_protocol` in `zzrouter-node version --json`.
Coordinators accept peers only within that minimum/maximum window. Workers
advertise their version. Application semantic versions and cluster protocol
versions are separate.

Engine failure declarations, model features and typed provider install recipes require a compatible
provider configuration on every node. Upgrade incompatible peers
in one maintenance window before rejoining them.

The internal Ollama process-list response also carries optional `provider`
metadata for coordinator access filtering. This additive response field does
not change the protocol version or provider-sync schema. A restricted team does
not see entries from a worker that omits provider identity; unrestricted callers
retain existing visibility. Public `/api/ps` responses strip this internal field.

Before each provider-sync round sends bytes to a worker, the coordinator obtains
fresh protocol evidence through the existing mTLS internal version query and
applies its local protocol window. Cached UP status, pairing success and a probe
from an earlier round do not authorize a push. Unreadable, missing, zero or
out-of-window protocol evidence prevents the POST and leaves that worker missed
in the existing partial/pending sync report. Compatible peers still receive full
provider configs, schemas and assets.

A worker can restart on another binary between probe and POST. Receiver-side
strict validation remains the backstop: incompatible bytes are refused before
config, schema or asset writes. This gate does not project newer configurations
into an older schema, and an older coordinator without it can still attempt a
push that the worker refuses.

Protocol 28 requires both coordinator and workers to preserve the exact GGUF file in catalog names and inference targets. Peers on protocol 27 or earlier can discard the filename and run a different variant. Upgrade all peers together.

Protocol 27 requires every peer to accept `version_source` on source-archive providers. Protocol 26 rejects that combination during provider sync. Upgrade the coordinator and workers together.

Protocol 26 raises both the current version and minimum to 26. The single
internal run start replaces `env_vars` with `environment` and accepts
`replace`. The separate `/internal/runs/load` route is removed. Provider schemas add `kv_bytes_parameter` and replace
`activity_probe` with `observe`. Calibration adds
`POST /zzrouter/v1/internal/calibrations`. Upgrade the coordinator and every
worker together, preserving CA and node identity state.

Protocol 25 raises the minimum from 23 to 25. Provider configuration carries
strict `operations` and `runtime.listener` declarations. Exact-run execution
rechecks definition and target revisions on the owning worker. Stored Responses
forwarding also carries protected caller ownership through the existing mTLS
routing hints; workers must not merge separate callers into their synthetic
cluster identity. Older peers cannot safely interpret these contracts.
Upgrade the coordinator and every worker together in a maintenance window,
preserving CA and node identity state. Existing pre-write provider-sync validation
continues to refuse incompatible definitions. See
[provider extensibility](provider-extensibility.md).

Protocol 24 keeps minimum 23 for rolling upgrades. Install-plan replies add
`script_export`, containing a planner-approved POSIX command script or a refusal
reason. The executing node evaluates hidden hooks, managed environments and
other execution context before JSON serialization. Coordinators forward that
decision unchanged. On protocol-23 workers the field is absent, so updated
clients offer managed execution without constructing a script from preview
commands. Upgrade the coordinator first, then workers. Install execution and
plan identity are unchanged; this does not change provider configuration.

Protocol 23 raises the minimum from 22 to 23. A worker rejects a model's
provider qualifier when it conflicts with the coordinator's trusted provider
binding. Older workers can reinterpret that model as a different provider,
bypassing the destination policy admitted by the coordinator. This applies to
both routes and direct model forwarding. Upgrade all peers together using the
maintenance procedure below; a new coordinator must not route to protocol-22
workers. Public request shapes are unchanged.

Protocol 22 raises both the current version and minimum from 21 to 22. Source
recipes declare release-curated optional dependency components. Their selected
IDs travel through install requests, accepted plans and activation manifests.
Older strict loaders reject the new declarations. Upgrade coordinator and
workers together, preserving CA and identity state. Existing installations
without selected components remain valid; adding available choices alone does
not require a reinstall.

Protocol 21 raises both the current version and minimum from 20 to 21. Managed
Python recipes select OS-specific companion builds and verification checks;
GPU prerequisites can select their vendor by OS. Older strict loaders reject
these fields and the fixed PyTorch MPS check. Upgrade coordinator and workers
together, preserving CA and identity state. Existing Linux and Windows ComfyUI
effective recipes remain unchanged and need no reinstall. Install routes and
jobs remain unchanged.

Protocol 20 raises both the current version and minimum from 19 to 20. Managed
Python index declarations carry OS-specific `indexes.platforms` branches, which
older strict config loaders reject. The completed protocol-20 build also declares required mutable folders with `runtime.data_subdirs`. Upgrade coordinator and workers together,
preserving CA and identity state. Install routes and jobs are unchanged. Existing
Linux ComfyUI payloads need no reinstall because their effective recipe is unchanged.

Protocol 19 raises both the current version and minimum from 18 to 19. Only the
coordinator initiates cluster connections. Pinned enrollment, typed held polls
and coordinator-relayed model uploads replace reverse callbacks and peer pulls.
Upgrade every node together; preserve the CA and node identity keys. There is
no protocol-18 fallback. See [cluster networking](cluster_networking.md).

Protocol 18 raised both the current version and minimum from 17 to 18. Terminal
job events, snapshots and lists carry `expires_at` and all peers must enforce
retention through the idempotency replay window, including a fresh request that
reuses an older job ID. Every peer is 18, so absence of terminal expiry is not a
compatibility case. Upgrade coordinators and workers together using the
maintenance procedure below. Jobs are in memory and disappear on restart;
persisted rollout history survives without recreating terminal jobs.

Protocol 17 raises both the current version and minimum from 16 to 17. Provider
synchronization carries the operator-owned `schema:` block in `config.yaml`,
which protocol-16 strict loaders reject. The existing fresh-evidence gate sends
no provider push to a protocol-16 peer. Upgrade coordinators and workers together
using the maintenance procedure below before declaring new engine flags.

Protocol 16 raises the minimum from 15 to 16. Provider synchronization carries
`capabilities.architectures`, which older strict loaders reject. Internal
`/zzrouter/v1/internal/nodes/compatible` requests carry `architecture` and
`allow_unknown_architecture`
so deployment selection and storage admission apply the same compatibility rule.
Upgrade coordinators and workers together.

Protocol 15 raises the minimum from 13 to 15. Provider synchronization carries
per-node enable choices, `nodes.<node>.enabled`, which older strict loaders
reject, and a worker records its own choice through a new coordinator route,
`PUT /zzrouter/v1/internal/providers/{name}/enabled`, that older coordinators
lack. It also carries a base runtime's `runtime.exclude_parameters`, which older
strict loaders reject. Upgrade every node together using the maintenance procedure below.

Protocol 14 adds optional `unknown_cause` and `weights_mib` assessment fields and
independent `capacity_mib` evidence on unknown rows. The minimum advances from
12 to 13, retaining exactly one previous protocol for rolling upgrades. Upgrade
the coordinator first, then protocol-13 workers using the compatible rollout
procedure below; protocol-12 peers must upgrade before rejoining. Context-aware
older fit/no_fit decisions survive; older unknown replies without a cause carry
`node_outdated`. Replies lacking context evidence also carry `node_outdated`,
and missing worker replies carry `node_unreachable`. No fit or admission policy
changes. New fields remain absent when the worker cannot supply them.

Protocol 13 added optional context-aware memory assessment fields and non-strict
provider schema metadata. Its minimum was 12 for rolling upgrades. Node
aggregation and run previews downgrade replies lacking `context_mode` to unknown,
including older positive assessments. New schema metadata is outside strict
diagnostics; MLX's usable fraction and minimum context are release-owned,
provider-level schema metadata that older workers ignore.

Protocol 12 raises the minimum from 11 to 12. Provider synchronization carries
`features.tools`, `requires_parameters` and HTTP evidence descriptors. Older
strict loaders reject these names and fields. Upgrade every node together using
the maintenance procedure below. Public capability booleans retain their wire
shape, so this does not bump the OpenAI SpecVersion. Protocol 12 also adds
optional node-row and run-preview capacity assessments; a reply without one is
unknown and never qualifies a node as compatible.

Protocol 11 raised the minimum from 10 to 11. Provider synchronization carries
`embeddings` and `reranking` features and feature `health_check` overlays. Older
strict loaders reject these names and fields. Upgrade every node together using
the maintenance procedure below.

## Contributor policy

Change `ClusterProtocolVersion` in [protocol.go](../pkg/version/protocol.go)
when the wire contract changes. Raise both it and `MinClusterProtocolVersion`
when old peers would reject, misread or mis-handle the new bytes. Optional fields
that old peers safely ignore may keep the previous minimum for one release.
An optional observation field in a worker reply needs no bump when its absence
already means the engine reported no captured evidence: an older peer's omission
is read correctly. This narrow exception applies to run `cache` observations,
which preserve maximum 14 / minimum 13. Fields whose absence would be misread,
or that change a decision, still require a bump under the policy above.
A bug fix without a wire change does not require a bump.

Internal inventory GETs support HTTP ETag revalidation. The validator covers the complete response, including resource samples; 304 is accepted only against matching retained publication evidence. Unconditional 200 responses remain compatible. Authenticated health replies may include an optional resource sample; absence or malformed data is unknown. These observations do not change required peer bytes or mutation acknowledgments, so protocol 18 remains unchanged.

The ownership receipt and fresh provider-sync evidence gate do not change the
wire contract or require a protocol bump. Future managed provider fields that
older schemas reject still require the normal protocol/minimum change. The
rollback reader floor, v0.2.0, is separate from the protocol window: targets before
it, including public v0.1.0, require the
[manual provider-config recovery procedure](install.md#manual-recovery-for-targets-before-v020).
See [the configuration rollback boundary](install.md#configuration-rollback-compatibility-floor)
for retained operator edits, unavailable providers and the receipt requirement.

Protocol 7 raises the minimum from 6 to 7. Every asynchronous download or peer
sync is admitted with an immutable observable job before physical work starts.
Jobs retain transfer bytes through feature publication and terminal events, with
fractional progress, speed and cancellation metadata applied before emission.
Coordinators retain these outcomes independently of worker download cleanup and
job expiry. Old workers can accept unobservable work, so all peers must upgrade
together using the maintenance procedure below.

Protocol 6 raised the minimum from 5 to 6. Every worker resolves reserved
run parameters `keep-alive` and `evict-idle-on-memory-pressure` through the
provider tier tree and keeps them out of engine argv. Older workers ignore
tree idle settings or pass eviction flags to engines. Upgrade all peers
together using the maintenance procedure below.

Protocol 5 raised the minimum from 4 to 5. Internal model deletion carries an
exact physical name, provider, registry and source id. Every serving node must
guard that target against frozen run reservations and configured variant references,
and serialize deletion/publication with cold starts, queue admission and daemon
adoption. Old workers can ignore these fields or delete held weights. All peers
must upgrade together using the maintenance procedure below.

Protocol 4 raised the minimum from 3 to 4. Internal model show preserves
the selected provider, registry/source id, compact projection and native
uncataloged-read selector. A protocol-3 worker ignores those selectors, which
can select another source/backend or return oversized metadata. Upgrade every
peer together using the maintenance procedure below; this change has no rolling
compatibility window. Public full-detail callers retain their response shape.

Document both old and new values, the contract change and upgrade procedure in
the public changelog. A compatibility window requires explicit support for both
versions in the relevant code and tests.

## Operator procedure

Before a protocol cutover, stop inference, disable automatic updates, ensure
every node is reachable, and retain binary/configuration rollback copies.
Install matching node/launcher bundles on every node. Verify each running
version, protocol, health and a request pinned to that node. If cutover fails,
restore a compatible cluster before resuming inference.

Every release publishes `release.json` with `version`, `cluster_protocol` and
`min_cluster_protocol`. The release pipeline runs the built linux/amd64 node's
`version --json` command to read its protocol window, then includes the manifest
in `checksums.txt`, authenticated by the same Sigstore bundle as the archives.
The rehearsal script reads the freshly built node the same way. Protocol values
remain owned by [protocol.go](../pkg/version/protocol.go).

The serial rollout API fetches the exact target's manifest and verifies it through
the update verifier before accepting a job. A missing manifest returns HTTP 409
`release_manifest_missing`; verification failures follow the existing update
failure path. It reads every peer's current protocol window, including peers
outside the selected nodes. An unreadable window on a selected node or the
coordinator returns HTTP 503 `node_unreachable` with `Retry-After`. An unselected
peer that cannot be read (a sleeping worker) does not block the rollout: it is
not updated, the rollout lists it in `unchecked_peers`, and the protocol gate
decides whether it rejoins when it reconnects.

A target protocol outside the running coordinator's accepted window, or a target
minimum above an unselected peer's protocol, returns HTTP 409
`protocol_cutover_required`. The detail names the node and protocol values.
Refusal creates no job, changes no rollout history, and sends no update command.
Even selecting every node cannot bypass this gate: workers update before the
coordinator, so a protocol cutover requires the maintenance procedure above.
A peer that becomes unreachable after acceptance can remain pending until it
reconnects.

Compatible signed updates can use the serial rollout API. It is not an atomic
all-node cutover or a recovery mechanism for incompatible peers. See
[installation and updates](install.md).
