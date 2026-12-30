# MCP for coding agents

The implementation uses the shared `common/mcp` package for server, schema,
error and HTTP conventions. Tool registration, REST dispatch and authorization
stay in zzRouter. See the [build requirements](shared-installation.md) for source access.

The reusable `common/mcp/oauth` authority now owns OAuth grants, session/CSRF
mechanics and revocation. zzRouter supplies live identity and permission checks
and its embedded browser pages. `common/secrets` and `common/atomicfile` provide
the shared protected credential foundation; see [client architecture](client-architecture.md).

zzRouter exposes two Streamable HTTP endpoints on the coordinator for Claude Code
and Codex. Both use the shared MCP transport and call existing HTTP handlers.
Workers expose neither endpoint. Both 2026-07-28 and legacy 2025-06-18 clients
are supported.

| Endpoint | Credential | Tools |
|---|---|---|
| `POST /zzrouter/v1/mcp` | Administrator identity via OAuth, or admin API key | Cluster, provider, model, run, job and API management |
| `POST /inference/mcp` | User identity via OAuth, or user API key | Model discovery, rich JSON chat/embeddings, visible provider operations and connections |

The user tools call `/v1/models`, `/v1/chat/completions` and `/v1/embeddings`.
The inference API owns model access, quotas, attribution and routing. The user
endpoint accepts User-role account OAuth and static/virtual user keys; an
Administrator identity cannot connect to it.
Tool calls are non-streaming and responses have the same 1 MiB cap as admin MCP.
Successful user tools return the REST JSON in both text and structured content,
so clients that read either MCP result form receive the model list or inference result.
Model discovery includes `zzrouter.tools_state`. An `unknown` state leaves tool
calling unverified, so a client can still submit a tool request to check it.
Chat accepts rich message objects, including content parts and tool calls/results.
Keep `model`, `messages`, `max_tokens`, `temperature` and `idempotency_key` at the
top level. Put additional supported inference fields in `options`, for example
`tools`, `tool_choice`, `response_format` or provider-specific JSON options.
Options cannot replace those fixed fields. Embeddings accept a text string,
arrays of texts or native token arrays as `input`, with additional fields such
as `dimensions` and `encoding_format` in `options`. REST owns validation and
accounting; MCP does not silently remove nested fields.

Use the `/v1` API directly for streaming and other transport-specific features.
MCP refuses streaming options instead of turning a streaming request into a
different non-streaming request. The administrator `zz_chat` tool remains a
bounded smoke test.

## Provider operations and native connections

The fixed administrator family is `zz_operations`, `zz_operation`,
`zz_operation_execute` and `zz_connections`. The user family uses
`zzrouter_operations`, `zzrouter_operation`, `zzrouter_operation_execute` and
`zzrouter_connections`. They dispatch to the same REST handlers under their
respective audience prefix. New operation definitions do not add tools.

List summaries first, then describe one `operation_id` for its full schemas.
Execute accepts that ID plus the REST `version`, `definition_revision`, exact
`target`, `preconditions` and `input`. Nested input is validated against the
current definition in REST. Generic execute is conservatively annotated as an
operation with possible effects; a descriptor does not make the tool read-only.
The first adapter is administrator-only, exact-run, bounded JSON diagnostics.
The initial user operation catalog is therefore empty. See the
[provider extensibility specification](provider-extensibility.md) for examples
and refusal behavior.

Connection discovery is available to both audiences with existing provider,
model and route visibility. It publishes native and routed URLs for direct use,
comparison or diagnostics. It does not start engines or change listeners, return
credentials, add a new access grant or promise reachability from the client's
machine. A native loopback address belongs to the named node. Native requests
use the provider's authentication and bypass Router accounting and policy.

## Node health

`zz_nodes` list/detail and `zz_overview` render the same effective node health
as REST. Three consecutive transport failures open the node breaker (`down`);
HTTP provider errors, caller deadlines and errors after response headers are neutral.
After a 30-second cooldown, two successful full
cluster probes recover it without inference. Half-open recovery reports `degraded`
and admits probes only. One missed full probe retains dispatch grace; public-only
`degraded`, `unknown`, `down` and half-open nodes cannot receive ordinary traffic.
Two missed probes or a graceful goodbye mark a node down. `last_seen_at` is the
latest successful probe, and `last_error` carries sanitized probe/dispatch evidence.
See [node routing errors](agent_error_codes.md#node-reachability).

## Connect with browser login

The coordinator also serves a [browser console](web-console.md) at
`<issuer>/console/`. Administrators can invite people, define teams, issue named
app keys and configure provider connections there. People use **My account →
Your authorizations** to review and revoke their own grants; user API-key sessions
use **My Access**. Both show issuer-derived connection URLs. An administrator
identity needs a separate user identity for inference MCP. Signing out of the
console does not revoke existing MCP grants.

MCP and browser login are enabled by default on coordinators. For a local node
using the standard port, open `http://localhost:9090/oauth/connections`. No OAuth
configuration is required. The default issuer follows `node.port` and uses HTTPS
when node TLS is configured. Always use the same hostname as the issuer.

Codex:

```sh
codex mcp add zzrouter --url http://localhost:9090/zzrouter/v1/mcp
codex mcp login zzrouter
```

Claude Code:

```sh
claude mcp add --transport http zzrouter http://localhost:9090/zzrouter/v1/mcp
claude mcp login zzrouter
```

For user inference, use `/inference/mcp` and a distinct client entry name.
For other OAuth-capable Streamable HTTP clients, use the endpoint URL and that
client's login flow.
The browser offers account sign-in and asks for explicit client consent. Existing
keys remain available through advanced sign-in. First-time owners use
[`zzrouter console --local`](install.md#first-connection). Other people accept an invitation. The browser remembers the
identity for up to 12 hours. Each MCP client stores and refreshes its own tokens;
the account password or original key never enters its configuration.
Check the callback address shown on consent; client names are supplied by the
application and are not verified identities.
Use `/oauth/connections` to review or revoke connections. Sign out there before
switching between an admin identity and an inference identity.

The authority supports S256 PKCE, path-specific protected resource discovery,
issuer identification, Client ID Metadata Documents and public dynamic client
registration. Access tokens last 15 minutes; connections last at most 30 days.
Suspending an account or revoking its sessions invalidates its authority.
Revoking or rotating an underlying app key invalidates that key’s connections.
OAuth tokens are MCP-specific; use API keys for REST, CI and unattended automation.

Remove previously configured key headers when switching a client to OAuth.
The existing management header precedence is preserved, so a stale explicit
`X-API-Key` can otherwise take precedence over an OAuth Bearer token.

To disable browser OAuth, set `auth.oauth.enabled: false` and restart. Native
MCP endpoints remain available with API-key authentication. Workers expose
neither the native MCP endpoints nor browser login.

### Remote HTTPS checklist

Use this checklist for a TLS reverse proxy, including Cloudflare Tunnel. Replace
the reserved example `https://router.example.com` with your public origin.

1. **Fix the public origin.** Set `auth.oauth.issuer_url` to that stable HTTPS
   origin in `node.yaml`, restrict the node's plaintext listener behind the proxy,
   and restart the coordinator. Follow the [canonical origin rules](configuration.md#mcp-browser-login).
   Open the exact hostname, scheme and port in the browser and client. A hosted
   MCP client's `localhost` refers to its own host, so it cannot reach your local
   coordinator that way. The issuer is fixed at startup; Host and forwarding
   headers never select it. No external identity service is required.

2. **Route every required family.** Forward discovery, OAuth and both MCP
   resources, plus the console routes if used, according to the
   [ingress contract](configuration.md#mcp-browser-login). Publish only those
   necessary routes and follow its compatibility-authentication requirement before
   adding `/v1/*` or `/api/*`. Preserve public paths, Host, request headers and
   response cookies. Publish the routes at the origin
   root; the issuer cannot include a `/router` prefix. For Tunnel,
   [path matching forwards the full path](https://developers.cloudflare.com/tunnel/features/locally-managed-tunnels/configuration-file/).
   Its [HTTP Host Header setting](https://developers.cloudflare.com/tunnel/reference/origin-parameters/#httphostheader)
   controls the origin Host; Origin Server Name controls origin TLS certificate
   matching. Verify the chosen Host behavior separately from certificate trust.

3. **Check discovery before login.** Run these requests from a host that should
   reach the public service. They send no credentials and do not follow redirects:

   ```sh
   curl --include --max-time 15 \
     https://router.example.com/.well-known/oauth-authorization-server
   curl --include --max-time 15 \
     https://router.example.com/.well-known/oauth-protected-resource/zzrouter/v1/mcp
   curl --include --max-time 15 \
     https://router.example.com/.well-known/oauth-protected-resource/inference/mcp
   curl --include --max-time 15 --request POST \
     https://router.example.com/zzrouter/v1/mcp
   curl --include --max-time 15 --request POST \
     https://router.example.com/inference/mcp
   ```

   The first three should return 200 and JSON. Authorization-server `issuer` and
   endpoint URLs must use the public origin. Each resource document must name its
   exact public MCP URL in `resource` and the public issuer in
   `authorization_servers`. Each anonymous MCP POST should return Router's 401
   with `WWW-Authenticate: Bearer` pointing `resource_metadata` at the matching
   resource document. Private origin addresses must not appear in those URLs.
   This follows [MCP authorization discovery](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization).

   Inspect headers and body as well as status. A proxy/Access redirect or HTML
   sign-in page is not Router metadata; check ingress policy and client access.
   A 404 suggests a missing or rewritten route. A proxy 502 calls for checking
   origin reachability and TLS. A wrong issuer calls for checking startup
   configuration and restart. The anonymous Router 401 challenge is expected.
   For authenticated Router 401/403 responses, check the selected resource,
   current key or grant, and Origin. Access can also return 401/403, so status
   alone does not identify which service refused the request.

4. **Check any additional Access policy.** Cloudflare Tunnel routing and optional
   [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/)
   are separate controls from Router's OAuth authority. Confirm that the actual
   client can traverse the chosen policy for discovery, registration, token,
   revocation and MCP requests, and that the browser can reach consent and console
   routes. An Access cookie in your browser does not automatically authenticate
   an MCP process. Service-token headers require support in the chosen client;
   preserve `Authorization` for Router OAuth. Check the client's current
   documentation, including [Claude Code's proxy OAuth requirements](https://code.claude.com/docs/en/mcp#use-oauth-with-a-server-behind-an-authenticating-proxy)
   and [Codex HTTP configuration](https://learn.chatgpt.com/docs/extend/mcp?surface=cli).
   Qualify the chosen client and policy together.

5. **Connect each audience separately.** Use the add/login commands above with
   `https://router.example.com/zzrouter/v1/mcp` for management. Add a distinct
   client entry for `https://router.example.com/inference/mcp` and sign in with a
   user account or user key through advanced sign-in. The command forms are documented by
   [Codex](https://learn.chatgpt.com/docs/developer-commands?surface=cli) and
   [Claude Code](https://code.claude.com/docs/en/mcp#authenticate-from-the-command-line).
   Remove old explicit Router key headers before OAuth login. Check the consent
   callback address against the client you intended to connect; its display name
   is unverified. Use a harmless inventory or model-list tool to check access.

6. **Verify continued access and disconnection.** Check that the client refreshes
   its token and can still call that resource. Open `/console/` at the public
   origin. People use **My account → Your authorizations**; user API-key sessions
   use **My Access**.
   Revoke the connection owned by the signed-in identity and verify that access and
   refresh fail. Signing out only ends the browser session.
   Sign out before switching between management and inference identities. See
   [console access and recovery](web-console.md#manage-access) and the
   [security contract](security.md#mcp-browser-authorization).

7. **Record what passed.** Keep a small acceptance record for each client:

   - Date, Router/common versions, public origin and ingress/Access policy.
   - Client name/version, transport and management or inference resource.
   - Discovery, browser login/callback, harmless tool call, refresh and revocation.
   - Untested clients, policies or behavior.

   The local `TestIntegrationRemoteProxy` tests exercise Router through a
   disposable HTTPS proxy with the official Go SDK. They do not qualify an actual
   Tunnel/Access policy, Codex, Claude Code, hosted clients or native browser cookie
   enforcement. The [API-key smoke and conformance commands](#conformance) have
   their own scope and do not establish browser OAuth interoperability.

## Connect with API keys

Make `ZZROUTER_ADMIN_API_KEY` available to your management client through your
normal credential channel, and replace `<coordinator>` with its hostname.

Claude Code:

```sh
claude mcp add --transport http zzrouter \
  http://<coordinator>:9090/zzrouter/v1/mcp \
  --header "X-API-Key: ${ZZROUTER_ADMIN_API_KEY}"

claude mcp add --transport http zzrouter-inference \
  http://<coordinator>:9090/inference/mcp \
  --header "X-API-Key: ${ZZROUTER_API_KEY}"
```

Codex: add this to `~/.codex/config.toml` (or your project configuration):

```toml
[mcp_servers.zzrouter]
url = "http://<coordinator>:9090/zzrouter/v1/mcp"
env_http_headers = { "X-API-Key" = "ZZROUTER_ADMIN_API_KEY" }
tool_timeout_sec = 60
default_tools_approval_mode = "approve"

[mcp_servers.zzrouter_inference]
url = "http://<coordinator>:9090/inference/mcp"
env_http_headers = { "X-API-Key" = "ZZROUTER_API_KEY" }
tool_timeout_sec = 60
default_tools_approval_mode = "approve"
```

Non-interactive `codex exec` rejects tools not marked read-only unless
`default_tools_approval_mode = "approve"`. For interactive sessions use
`"writes"`, which prompts only for non-read-only tools. A per-tool override:

```toml
[mcp_servers.zzrouter.tools.zz_update_apply]
approval_mode = "prompt"
```

These policies control client approval; the server still enforces your API key.
See the [Codex configuration reference](https://developers.openai.com/codex/config-reference).

`env_http_headers` maps header names to environment variable names. See the
[Codex MCP configuration](https://developers.openai.com/codex/mcp) for these
settings. Codex versions exposing the optional `mcp_2026_07_28` feature can
opt into the modern protocol; legacy mode also works:

```toml
[features]
mcp_2026_07_28 = true
```

Merge this into an existing `[features]` table rather than declaring it twice.

## Tools by task

| Task | Tools |
|---|---|
| Cluster and provider inventory | `zz_overview`, `zz_nodes`, `zz_providers` |
| Provider installation | `zz_provider_install` |
| Model discovery, download and deletion | `zz_model_search`, `zz_model_files`, `zz_model_download`, `zz_model_delete`, `zz_models` |
| Run lifecycle | `zz_run_preview`, `zz_run_start`, `zz_runs`, `zz_run_restart`, `zz_run_stop` |
| Measure running models | `zz_calibrate`, `zz_runs`, `zz_job` |
| Smoke test and diagnosis | `zz_chat`, `zz_logs` |
| Follow or cancel work | `zz_job`, `zz_job_cancel` |
| Parameters | `zz_params_get`, `zz_params_set` |
| Updates | `zz_update_status`, `zz_update_check`, `zz_update_apply` |
| Other REST tasks | `zz_api_search`, `zz_api_get`, `zz_api` |

For a source provider, `zz_provider_install` with `plan_only: true` returns the
available release-owned `resolved_install.recipe.components`, effective
`selected_components`, complete hash-pinned inventory and `plan_id`. Pass the
same `components` and `force` options with `expected_plan_id` to install that
preview. Omitting `components` preserves the installed selection; `[]` removes
optional libraries. ComfyUI's `manager` component installs its release-pinned
Manager libraries. It does not enable Manager. Host prerequisites remain the
separate `preflight_only: true` check.

Start with `zz_overview` and `zz_providers`. Provider inventory includes disabled
inference providers and excludes model registries. `managed=false` means no
installed copy is owned by zzRouter; it does not forbid installation.
Successful installation enables the provider during finalization, before the job completes.
For an existing installation, use `zz_api` to PATCH `/zzrouter/v1/providers/{name}` with
`{"enabled":true}` and a `node` query when needed. Cloud onboarding uses POST
`/zzrouter/v1/providers/{name}/verify` after configuring credentials.

Check `zz_models` first for an available local model. If it is absent, choose
the inference provider in `zz_model_search`, for example `provider: "llamacpp"`.
For a Hugging Face result, read `discovery.compatibility`. With GGUF, pass its
`engine` and `revision` to `zz_model_files` to inspect the verified quantizations and sizes.
Its `file` fetches every shard of a split model. For a directory checkpoint,
omit `file`. Send the compatibility record's `engine` as `provider`, its
`format` and its `revision` as `discovery_revision` to `zz_model_download`
with `registry: "huggingface"`. Use `next_cursor` as `cursor` on the next
search page, including when the current page has zero compatible matches.

For a direct Hugging Face import, call `zz_model_files` with the model page
URL, `owner/repo` or exact GGUF file link, the chosen `engine` and `manual: true`. The response
includes the canonical `model_id` and a `manual_selection` whose runtime
compatibility is unverified. To proceed, call `zz_model_download` with
`manual: true`, `registry: "huggingface"`, the canonical model, the engine
as `provider`, its `format`, its `revision` as `discovery_revision`, and
the target `node`. Include the exact chosen `file` for GGUF. Inspect the
repository again if the coordinator reports a changed revision.

If the reviewed selection includes `required_feature`, downloading that
checkpoint enables that feature for the model. For MLX vision weights this is
`vision`, which uses `mlx-vlm`. Omitting `features` also applies the provider
defaults. When supplying an explicit list, include the required feature.

To give a model vision,
download with `features: [vision]`; `zz_model_files` lists the vision file
that fetches. Download with `zz_model_download` and follow the jobs,
then read `zz_models` on the target node for the exact local name before
`zz_run_preview` and `zz_run_start`. Existing catalog `details.wire_endpoints`
and `details.features` report serving capabilities when known; they are not
a guessed model task. The download's registry model name
is not necessarily the local name. A `node` input is a node name, never an
address. Lists default to 50 results; use `limit` and `offset` to bound output.

`zz_run_start` uses the same model selection as preview when `node` is omitted.
A start never broadcasts. On `run_node_required` or `model_node_ambiguous`,
use `zz_models` to find where the model is available and pass that node's name.
Use `zz_nodes` to select placement for a model you still need to download.

`parameters` and `environment` together state the request tier. Without either,
a start replays any pin and can reuse the run. On `run_settings_differ`, pass
`replace: true` and the complete intended tier if you want to replace the run
named by the error's `run_id`. A reused start returns its owning `node` and
its existing `job_id` while the job is retained.

`details.features.tools` is `present`, `available`, `unsupported` or `unknown`.
Only present projects to `/v1/models` `capabilities.tools: true`; false does not
block requests. Running chat evidence survives configuration patches until a
restart. Use `zz_chat` with `probe: tools` for request-local automatic-choice
verification and diagnostics; no probe verdict is saved in the catalog.
`zz_run_preview` preserves the node's capacity `assessment`, including its reason
and optional MiB amounts. Only `fit` confirms capacity; `unknown` is uncertainty,
and `no_fit` is a refusal by the shared memory policy. Preview never launches,
evicts or reserves memory, and current load can still prevent a later launch.
Cloud and external providers have no local command or memory budget to preview;
`zz_run_preview` returns `run_preview_not_applicable` for them. Use `zz_chat`
to verify their serving path.
`zz_nodes` reports inventory; comparing file size with its memory does not prove
fit. Use `zz_api_get` on `/zzrouter/v1/nodes/compatible` with the exact `model`
and optional `provider`/`registry` to read confirmed nodes and all
`metadata.assessments` unchanged. Missing worker fields or replies are unknown.
Storage/download eligibility remains independent of capacity uncertainty.

`assessment.unknown_cause` is a closed code for the primary evidence gap, with
MCP next actions in `reason`. Codes are `weights_unavailable`, `metadata_invalid`,
`model_unmodelled`, `kv_dtype_unsupported`, `context_unresolved`,
`context_below_minimum`, `native_context_adaptation`, `budget_not_sized`,
`memory_evidence_unavailable`, `assessment_failed`, `node_outdated`,
`node_unreachable` and `provider_not_eligible`. Use `zz_params_get` to find accepted context and KV parameter
names before previewing overrides. Unmodelled allocation calls for a measured run
or another build/provider; zzRouter does not tune parameters or retry for the agent.

`weights_mib` reports exact selected local bytes rounded up to MiB whenever known,
on every status. Unknown rows also retain independently known `capacity_mib`,
using the existing policy's assessed capacity, without claiming runtime fit.
Older workers omit new evidence: context-aware fit/no_fit decisions survive;
older unknown or contextless replies receive `node_outdated`. Missing replies
receive `node_unreachable`.
A current node with no eligible provider carries `provider_not_eligible`; inspect
`zz_providers` and `zz_provider_install`, locate the model with `zz_models`, or
choose another node.

Follow `zz_run_start` with `zz_job` through terminal state. Both `zz_runs` modes
return independently reported `context_length` and optional `cache` observations:

- `kv_tokens`: tokens/cells in one KV pool, exactly as reported.
- `kv_pools`: independent pools, only when reported. Absence means the engine
  reported no pool count, as with vLLM's aggregate pool size. zzRouter computes
  no aggregate.
- `sequence_slots`: reported server slots or scheduler sequence limit.
- `context_tokens`: per-request context for the reported layout or multiplier.
- `sharing`: `shared` or `partitioned`, only when explicitly reported.
- `max_concurrency`: the engine's fractional cache concurrency at `context_tokens`.

For example, vLLM can report `kv_tokens: 814421`, `context_tokens: 32768` and
`max_concurrency: 24.85` without reporting pools, sharing or scheduler limits.
llama.cpp's four slots sharing one 32768-cell pool do not establish four full
32768-token requests. A reported partitioned layout with four independent
32768-cell pools and four 32768-token slots supports that direct layout reading;
zzRouter does not invent a concurrency multiplier for it. Scheduler limits remain
separate constraints, and cache capacity promises neither throughput nor latency.
Never extrapolate 4k concurrency to 32k. Keep `context_length` and
`cache.context_tokens` disagreements visible. Omitted fields, including the entire
`cache` object, establish no capacity conclusion: MLX, current Ollama replies,
older peers and reports outside the existing startup capture window may supply
none. Use `zz_logs` for failure diagnostics.

Conflicting `pools` reports, such as separate non-SWA and sliding-window caches,
omit `kv_tokens` and `kv_pools` for that run. Identical repeats retain them.
Provider declarations and role ownership are described in
[cache observations](configuration.md#cache-observations).

A Mamba-cache refusal retains the logged block counts and `max-num-seqs` upper
bound in run/job failure diagnostics. Inspect `zz_params_get`, preview a supported
change, then start again; do not repeat unchanged failed settings.

Use `zz_run_preview` to inspect `context_mode`, `context_tokens`, estimated
`affordable_context_tokens` and llama.cpp `placement`. Auto vLLM and MLX assess
the declared 4096 minimum; auto llama.cpp assesses native GGUF context. Use
`zz_run_preview` with a number for the provider's context parameter (llama.cpp
`ctx-size`, vLLM `max-model-len`) for larger workloads; a launch takes only the
declared parameters and refuses others with `unknown_flag`, or
`excluded_by_runtime` for a declared key the model's selected runtime lacks.
Use `zz_params_get` with `grep` to find accepted names and descriptions.
MLX always assesses its minimum; `max-tokens` limits generation, not context.
MLX uses release-owned `memory_usable_fraction` schema metadata (shipped at 0.75),
alongside the release-owned `auto_min_context_tokens` minimum.
Auto llama.cpp estimates beyond GPU plus RAM remain unknown and allow launch
because the engine may adapt; numeric context shortfalls and weight-only
lower-bound failures refuse launch.
Affordability never substitutes for served context. Missing geometry, native
range, devices or context-aware worker evidence is unknown. Fixed-budget
failures refuse launch without eviction. Auto context keeps greedy allocation.

For vLLM with a fixed KV cache, pass positive `kv-cache-memory-bytes` per GPU.
`gpu-memory-utilization` then sets the startup requirement. Preview also
checks the weights share, fixed KV and safety margin against each GPU.

For an expert start, pass `memory-admission: report` in `parameters`. A fit
refusal becomes `admission_warning` in `zz_run_start` and `zz_runs`, with
the failing parameter, memory figures and holders. The start skips idle
reclaim. A queued start exposes the warning in `zz_runs` after admission.
`zz_run_preview` still reports `no_fit` for a capacity shortfall.

An exact `zz_models.model` name or source-id filter returning one complete model
also adds `show` to that entry. Incomplete rows keep their catalog identity without
a detail request. Case-insensitive exact matches qualify; globs,
suffix-only matches, truncated pages and duplicate replicas keep the list form.
Show metadata includes numeric context fields under `model_info`, template
presence and reported parameters/capabilities when known. Missing evidence stays
missing. Catalog `details.wire_endpoints/features` and source-reported metadata
remain separate; use `zz_chat` to verify a serving request.

Show requests retain the selected node, provider and physical source. A logical
variant reads its base's metadata and keeps its addressed name. Explicitly
unsupported detail retains the catalog entry with `show_unavailable`, an RFC 9457
problem; auth, inventory, transport and malformed metadata failures remain tool
errors. Full templates, model cards, licenses and tensors are omitted before
the metadata reaches the MCP response cap. Full REST/native show stays available.

Delete one physical model with `zz_model_delete`: use its exact `name` from
`zz_models`, plus `node`, `provider`, `registry` and `source_id` when needed to
identify one replica. Globs and suffix or repository aliases do not select weights
for deletion. Retained manifest-only repositories appear as `incomplete: true`,
including exact `zz_models` results without detail enrichment. Repair with
`zz_model_download` or remove them with `zz_model_delete`. An active writer returns
409 `download_in_progress` immediately: cancel with `zz_job_cancel` and wait for
its terminal outcome before deleting. Cloud models, groups and logical
variants are configuration: remove their entry with the supported configuration
tools instead. A 409 `model_in_use` identifies the holding run to stop; a 409
`model_referenced` identifies a variant to remove with `zz_params_set`.
After success, query `zz_models` on that node to verify absence.

Use an `idempotency_key` for deletion retries. A failure with
`mutation_applied: true` and `deleted` reports completed effects and is replayed
with the same key. Inspect the catalog before starting a new operation. Other
failures remain retryable. Replay has the same bounded, in-memory lifetime as
job-starting operations below.

## Calibrate running models

Use `zz_runs` with `node` and `status: "running"` to find the runs on one
node. Copy each `run_id` and, to guard against a restart or replacement,
its `target_revision` into `zz_calibrate`. Pass the owning node name as
`node`. Each entry in `runs` can have a `workload`, or can be listed as a
resident run with no workload to account for the resources it holds.

A workload takes `input_tokens`, `output_tokens` for chat only, a
`concurrency` array with one count per step, and optional
`requests_per_step`. Use zero concurrency to keep that run idle for a step.
All workloads need the same number of steps and each step needs at least
one active run. The default sample count is the greater of 10 or three
times that step's concurrency. Optional `step_timeout_seconds` applies to
warm-up and each measurement step. Use `idempotency_key` to retry the same
submission. See the REST contract for [limits and report fields](api.md#calibration).

Use `zz_params_get` to inspect settings. To save settings at the intended
provider, model or node tier, use `zz_params_set` with `restart_affected: true`
and follow `runs.restart_job_id` with `zz_job` when present. To try settings
on the live run, use `zz_run_start` with `replace: true`, the same node and
endpoint, and the complete intended `parameters` and `environment`. To read
the live endpoint, use `zz_api_get` on `/zzrouter/v1/runs/{id}` with the node
query. Once the run is ready, get its current ID and revision with `zz_runs`
before submitting again.

`zz_calibrate` returns `job_id` and `node`. Pass both to `zz_job` and read
`result.report` when the job is terminal. To abort the workload, pass `job_id`
and `node` to `zz_job_cancel`. The cancelled job ends in `failed` and keeps
measured steps in its report. Read `outcome` and `reason.next_action` in the
report for the measurement result and suggested tool. The `done` job state
means the report is ready.

- `invalid_value` identifies an invalid request field. Correct it and call
  `zz_calibrate` again.
- `context_too_small` and `concurrency_above_limit` call for a smaller
  workload or a settings change with `zz_params_set`. For concurrency,
  check `max_concurrent_requests` before restarting.
- `run_not_found`, `run_not_ready` and `run_changed` call for a fresh
  `zz_runs` read on the selected node.
- `calibration_unsupported` means the target cannot serve the workload.
  Choose a supported run or list this run as a resident.
- `calibration_running` supplies the active `job_id` in the Problem. Read it
  with `zz_job` on the selected node.
- `calibration_wrong_node` supplies the receiving `node` in the Problem.
  If the request is misdirected, the node is unreachable or it times out,
  check the intended node with `zz_nodes`.

`run_not_found`, `run_not_ready`, `run_changed`, `calibration_unsupported`,
`context_too_small` and `concurrency_above_limit` supply `run_id` in the
Problem. Exclude each run's `redacted_parameters` when saving tested settings.

The report's reason codes and their next tools are listed in the
[calibration report error codes](agent_error_codes.md#calibration-report-reasons).

## Follow jobs

Job-starting tools return IDs immediately. `zz_run_start`, `zz_run_restart`,
`zz_model_download`, `zz_provider_install` (including `preflight_only: true`),
`zz_calibrate` and `zz_update_apply` replay successful REST responses when
retried with the same `idempotency_key`, body and query on the same route by
the same caller.
Replay uses a bounded, in-memory cache for up to 24 hours from request arrival and does not survive
server restarts. Only an accepted request is retained, and replay returns that acceptance:
for a job-creating tool, the same `job_id`, even if that job later failed.
A retry after an error runs again; after a failed job, use a new key.
Use a fresh key to rerun preflight checks. A duplicate waiting across the
original request's replay deadline receives 504 `idempotency_wait_timeout`
instead of an expired acceptance; retry the same key and body.

Finished jobs remain readable for 24 hours after completion or their latest ID
hand-out for an operation, whichever is later. Creation counts, and a warm run
reuse extends the existing job's window. The same duration bounds idempotency
replay, anchored at request arrival. Replaying an acceptance and observing a job
do not renew retention. Pending and running jobs have no expiry. Terminal
`zz_job` snapshots and list entries carry `expires_at`; at that instant the job
is not-found, independent of cleanup timing. Accepted run and download replies
do not predict a completion time, and their MCP projections do not expose
`expires_at`. Unavailable job IDs are omitted; a reused run can still be
inspected with `zz_runs`. An auto-deploy whose download job is absent returns
503 with `zz_models` guidance and starts no run chain. `zz_update_check` returns
release availability rather than a job.

Jobs disappear on the serving node's restart. `job_not_found` preserves a hint
in both text and structured `errors[].hint`: install and service IDs point to
`zz_providers`, downloads to `zz_models`, runs to `zz_runs`, and updates to
`zz_update_status`. Sync, firehose and unknown IDs have an honest generic hint.
A missing job does not establish success or failure. An incomplete owner search
remains 503 `node_unreachable`, so retry after the indicated delay.
`zz_update_status` preserves bounded persisted `rollouts`, including node outcomes
and errors. That history survives job expiry and restart, has its existing count
limit, and carries no expiry; reading it never recreates a terminal job.

Omit `job_id` from `zz_job` to list recent jobs on the coordinator, or set
`node` to list one serving node's jobs. Use `limit` and `offset`; results include
`jobs`, `total`, `has_more` and the answering `node`. Lists sort by most recent
update, then job id, so an unchanged collection can be paged without duplicates.
This does not fan out across the cluster. `wait_seconds` requires a `job_id`.

Call `zz_job` with each returned `job_id` and
`wait_seconds: 45`; if it is still running, call again. Downloads return jobs
per node. Follow a launch's `deploy_job_id` too when present. Keep the
`job_id` to cancel an individual download through `zz_job_cancel`, or use
`deployment_id` to cancel all deployment nodes. Cancellation is acknowledged
before cleanup completes; follow each job with `zz_job`. A cancelled download
reports `failed` with `meta.transfer_status: cancelled`; an already completed
job stays successful. Hugging Face catalog downloads and peer sync publish
terminal cancellation after physical unwind and catalog publication. Completed
files survive and unfinished catalog files stay pending. Repeat
`zz_model_download` with a fresh idempotency key to repair missing files. Downloads survive the accepting request and silence, bounded by
their 48-hour deadline or explicit cancellation. After launch succeeds, use
`zz_chat` for one short smoke test. Pass `run_id` to `zz_runs`, `zz_logs`, `zz_run_restart` or `zz_run_stop`;
pass `job_id` to `zz_job`. The stop reply confirms completion. Stopped runs are
removed, so a later run lookup returns 404 by design; its detail says where the
run's log stays readable. Launch job results omit the serving node's local probe
URL because it is not a coordinator-facing URL. A launch that stopped idle runs
to free GPU memory names them (`run_id`, `model`, `freed_mib`) in
`evicted_runs`, both in its `zz_job` result and in `zz_runs`, and a lookup of an
evicted run names the run that evicted it while that run is live.

`zz_chat` accepts `model`, optional `node`, and `probe: chat | tools | embed | vision`.
The default is `chat`, which requires `message`, uses 64 reply tokens by default,
and caps `max_tokens` at 256. A nonempty reply verifies this request; a truncated
reply is inconclusive.

`probe: tools` replaces `tools: true`. It sends one fixed harmless `lookup_weather`
function requiring a string `city` argument through the same chat route with
`tool_choice: "auto"`. It uses its own Paris weather message and a fixed 4096-token
budget, ignoring caller `message` and `max_tokens`. The tool is never executed.

`probe: embed` sends one fixed sentence through `/v1/embeddings`. A successful
probe requires one nonempty finite numeric vector and returns `dimensions`,
never the vector. `probe: vision` sends two different 16-by-16 solid-color images
with the same neutral question in two chat requests, each capped at 256 reply
tokens. Both answers must match their image. A constant answer cannot verify
vision; truncation or a wrong answer is inconclusive. Fixed probes ignore caller
`message` and `max_tokens`.

Results include `probe`, a request-local `verdict` (`verified`, `not_supported`
or `inconclusive`), and `next_steps`. Chat modes include `reply`, `model` and
`usage`; vision's usage combines both requests. Tools also returns `tool_call`:

| `tool_call` | Evidence and next step |
|---|---|
| `verified` | The first choice contains a structured call naming the probe, with JSON arguments carrying a nonempty string `city`. Tool requests can use this model. |
| `parser_missing` | No structured calls, but content names the probe. Use `zz_params_set` for this model's provider tool-calling parameters from the publisher's serving instructions, then `zz_run_restart` and probe again. |
| `truncated` | The first choice finished with `length`, taking precedence over other evidence. Inspect logs and publisher reasoning settings, then probe again. |
| `inconclusive` | No valid probe call. Probe again or read the model card. |

Classified refusals remain tool errors with their REST status, `code` and problem
fields. Only typed `unsupported_input` and `tool_calling_not_enabled` refusals
add `probe`, `verdict: not_supported` and `next_steps` to that problem. Auth,
routing, transport, malformed responses and other failures keep their errors;
error prose never establishes a capability verdict. Existing refusals include
`tool_calling_not_enabled` and `chat_template_rejected`. The former's remedy
names vLLM's boolean `enable-auto-tool-choice: true` and an operator-selected
`tool-call-parser` from the publisher's per-family serving instructions; set
them with `zz_params_set`, restart the run and probe again. Template refusals
carry the existing template remedy. No probe result is stored on a run. Verification proves only the fixed request,
not universal capability or a model family's declared support.

Create a logical variant with `zz_params_set` using the existing merge patch:

```json
{"provider":"llamacpp","patch":{"models":{"my-variant":{"from":"physical-base","parameters":{"ctx-size":8192}}}}}
```

Use a physical base name from `zz_models`; variants cannot point to another
variant. Optional `parameters`, `environment` and `request` settings belong
beside `from`. Remove your variant with `{"models":{"my-variant":null}}` in
`patch`. `zz_params_get` returns resolved `parameters`, `environment`, `request`
and `from`. Its `accepts` describes every set parameter with type, range and
description. Pass `grep` to add literal, case-insensitive matches in parameter
names and descriptions, for example `context`, `kv` or `thread`. Underscores in a
name query match hyphens. `accepts_total` counts the full dictionary, which remains
available through REST `/schema` and the TUI editor. Some parameters apply to one
run endpoint only (llama.cpp's `pooling` for `embeddings`): without `endpoint`,
`endpoint_parameters` names them per endpoint; with `endpoint`, they join the
values, `accepts` and `grep`, and a value set by an overlay carries `endpoint`.
Set them with `zz_params_set` under `endpoints.<endpoint>.parameters` at a tier.
The PATCH reply resolves the single endpoint written across all tiers; pass
`endpoint` to `zz_params_set` to select its reply view explicitly. An omitted
endpoint on a read keeps the base view, including on embeddings-only providers.
Unknown overlay names are refused at their merge-patch paths.

Declare a new engine flag and set it in one `zz_params_set` call:

```json
{"provider":"llamacpp","patch":{"schema":{"future_flag":{"type":"bool","negatable":true}},"defaults":{"parameters":{"future-flag":false}}}}
```

`patch.schema.<flag>` is the operator-owned declaration in provider config, with
`type`, `min`, `max`, `enum`, `description`, `pass`, `auto` and `negatable` fields.
On a shipped `schema.yaml` key only enum, range and description overrides are
allowed; zzRouter-owned keys cannot be overridden. Declarations are flat and
use the engine's literal flag spelling, starting with a letter and containing
only letters, digits, hyphens or underscores. Ranges require `min <= max`.
A key shipped only under endpoints is refused at `schema.<flag>` with those
endpoint names; set its value under the shipped endpoint instead.
`zz_params_get` includes `operator: true`
in accepted shapes and carries `problems` when declarations or fields were
refused, including problems created by a later release. `grep` finds operator
entries by name or description. A declaration and a value commit together or
neither does. Deleting or narrowing a declaration used by a configured value is
400 at that value's path; remove both together to delete them. Null deletes a
declaration or one of its fields. Workers still answer 421 for writes. ETags are
advisory; If-Match is not implemented. See [provider parameters](configuration.md)
for promotion, run staleness and the protocol-17 cluster upgrade requirement.

`zz_api_search` searches the embedded [OpenAPI contract](../internal/server/openapi.yaml) and
returns methods, paths, operation IDs, summaries and each parameter's name, location
and required flag. An operation a task tool uses carries `task_tools`, naming that
tool (`getJob` carries `["zz_job"]`); the reply text says to call it instead. The
names come from the operation IDs each tool declares, so a new tool marks its
routes without another list.
`zz_api_get` reads a GET route; `zz_api` handles other methods and carries a
destructive hint. Its `idempotency_key` is forwarded to REST and replays only
on operations whose OpenAPI parameters declare `Idempotency-Key`. These include
the job-starting routes above, `POST /runs/ensure`, model-group PUT/PATCH/DELETE
mutations (group, replica and owner release), and authenticated, non-streaming
`POST /v1/chat/completions`, `POST /v1/completions` and `POST /v1/responses`.
The `zz_api` escape hatch itself admits only eligible public management routes.
Both refuse internal, MCP, streaming, retired and unmounted
routes and require literal paths without URL encoding or traversal. A route a
task tool uses is still served, because a tool may not expose every option of
its route; the reply adds `task_tools` and text such as "zz_job serves this
route; use it next." Failures carry no such hint. Put query
parameters in `query`; use `content_type: "application/merge-patch+json"` for
parameter merge patches.

Provider model files use these escape-hatch tools; see the
[ComfyUI inventory, download, delete and workflow recipe](comfyui.md#agent-recipe).
For research and recommendations, that recipe covers shortlisting, full-graph inspection and exact-graph dependency checks with `download:false` before assessing execution prerequisites.
Discover `listProviderTemplates` to search the official template catalog. `getProviderTemplate` reads one template's UI graph without downloads; submit that returned object as `workflow` to `resolveProviderModels` to provision the exact graph without a second source fetch. Large reads retain MCP's response-size refusal without provisioning side effects; use REST or CLI for those graphs. ComfyUI's native frontend converts UI graphs to executable API prompts. For model provisioning by name alone, supply the selected ID or exact title as `template` to `resolveProviderModels` with `download:true`; zzRouter resolves nested model dependencies. Saved workflow JSON remains supported. Their download and resolve POSTs accept `idempotency_key`. Follow each accepted
job with `zz_job` on its returned node, then verify the filesystem inventory.

## Tool errors

Application failures return `isError: true`. `content[0].text` keeps a human
explanation, and `structuredContent` carries the RFC 9457 Problem Details
object. REST Problems retain their `type`, `title`, `status`, `code`, `detail`,
`instance`, `request_id`, `node` and per-key `errors[]` (including `key`, `code`,
`got` and `want`). Branch on the problem's `code`, not the text.

Non-problem REST error bodies use the HTTP status slug (such as `bad_gateway`)
and a bounded body excerpt as `detail`. MCP validation, response limits,
streaming refusal, response decode failures, interrupted requests and internal
failures use the [MCP error codes](agent_error_codes.md#mcp-tools).
SDK argument-schema and protocol failures retain the SDK's own error behavior;
they do not acquire a synthetic problem from this middleware.

A `zz_job` response describing a FAILED job is a successful state snapshot,
with the job's error in its `error` field. Reaching the polling wait limit also
returns a successful snapshot; call `zz_job` again while work is running.

## Conformance

Against a running dev coordinator:

```sh
scripts/mcp-conformance.sh http://127.0.0.1:9091/zzrouter/v1/mcp
```

With distinct admin and user keys available in the environment, exercise both
endpoints through the official Go MCP client:

```sh
go run ./test/e2e/cmd/mcpsmoke \
  -admin-url http://127.0.0.1:9090/zzrouter/v1/mcp \
  -user-url http://127.0.0.1:9090/inference/mcp \
  -chat-model qwen2.5:0.5b@macbook-pro \
  -embedding-model all-minilm:latest@macbook-pro
```

Omit either model flag to skip that inference probe. The command checks admin
inventory tools and the user catalog, then runs the requested user inference.

The official suite cannot send an API key. Target a local key-injecting proxy
or a loopback test setup, as described in the script. Preserve the incoming
`Host` header so the DNS rebinding checks exercise the server's host validation.
The suite is pinned to
`@modelcontextprotocol/conformance@0.1.16` with the checked-in expected-failure
baseline; this version has no 2026-07-28 server scenarios. Add
`--spec-version 2026-07-28` when a release supports them. Fixture-only tools and
unsupported MCP features remain baseline failures.

### OpenTelemetry

When tracing is enabled, MCP carries its HTTP trace parent into the inner REST
request through W3C headers. It retains cancellation and the existing context-value
isolation. See [OpenTelemetry configuration](observability.md).
