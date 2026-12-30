# Changelog

## Unreleased

- Build from source with public Go modules. Pull requests from forks and
  Dependabot now run the full Go test, lint, and vulnerability checks.

- Recheck provider settings when a queued model becomes eligible to start
  after a configuration reload. The launch now uses the updated idle timeout
  and pin policy.

- Document verified downloads for v0.2.3 and the separate installation steps for
  newer bundles. Include platform-specific inventories and nested license notices
  in the release workflow.

- Open the selected installation with `zzrouter console --local` without
  changing saved client connections. Preserve shared Windows tools and model
  files during cleanup and handle macOS paths containing spaces.

- Restore standalone binaries without overwriting a running executable in
  place. If restoring the launcher fails, put the original node back and keep
  the backup available for a retry.

- Return from a Discover catalog to the themed provider chooser with Esc.
  Keep the same columns across Hugging Face providers, including when repository
  names are long.

- Reuse verification for unchanged public Hugging Face revisions across Discover
  searches, including conclusive incompatibility. Concurrent searches share the
  same checks.

- Keep verified llama.cpp and Strata discoveries as each GGUF batch completes.
  Stop reading metadata once the file identifies an unsupported architecture.

- Report the full tool-calling state in model discovery while preserving the
  existing capability boolean. Test structured tool calls from Console model details.

- Show Hugging Face as the model source in the Console and TUI. Browse vLLM
  and llama.cpp by weight format and verify candidates against the selected
  engine release. Scan multiple Hub batches to fill each results page and
  show Hub download and like counts in the TUI.

- Publish verified Hugging Face discovery pages once in the Console and TUI.
  Keep the current page visible while a new catalog sort loads. Reuse cached
  searches when the coordinator applies the same page limit. Reuse verification
  for unchanged public checkpoints across sorts and show when to retry after
  Hugging Face rate limits discovery.

- Fill larger Hugging Face discovery pages in the coordinator with bounded
  parallel verification. Retain the continuation on shorter pages and skip
  vLLM evidence requests when the ranked list shows unsupported weight types.
  The web console and TUI each make one request per page.

- Search for model downloads by inference provider. Hugging Face results carry
  the runtime release, weight format and repository revision used to verify
  compatibility. Download review keeps that provider and the selected weights.
  The Console and TUI show exact GGUF filenames, local Ollama version tags and
  vLLM checkpoint configuration. Cloud connections can register a known ID,
  including Azure deployment names and Bedrock inference profiles.

- Import an unlisted Hugging Face model by URL with a manually chosen local
  provider in the Console, TUI, API or MCP. Review the weights and commit
  before downloading to a selected node. Runtime compatibility is unverified.

- Preserve the selected GGUF file through catalog refresh, routing and launch.
  Cluster protocol 28 requires upgrading the coordinator and workers together.

- Refuse conflicting provider install, upgrade and uninstall requests with HTTP 409.
  Equivalent legacy requests share their active job. Typed install plans remain exclusive.
- Expose run scope and lifecycle in MCP provider discovery. ComfyUI run and connection
  discovery use the launch's effective listener, including multiple IPv4 or IPv6 binds.

- Track ComfyUI releases and upgrade managed installs to the verified 0.46.0 archive.
  The versions report distinguishes the newest published release from the archive
  available to each node.

- Honor JSON and YAML output for `zzrouter ps` and `zzrouter ps list`.

- Read client configuration through the shared snapshot reader so concurrent
  Windows file replacement preserves read-only, complete-snapshot access.
- Close both sides of a ComfyUI browser WebSocket when its session or run ends,
  so a half-closed connection cannot hold up coordinator shutdown.

- Protect runs with declared busy probes from memory reclaim and idle expiry while their activity is unknown.
- Report the Ollama model's serving endpoint from its capabilities for both started and adopted runs.

- Calibrate chat and embeddings on live runs through `POST /zzrouter/v1/calibrations`,
  `zz_calibrate` or the console's Calibrations view. Compare workloads with
  resident runs alongside them, follow progress and read the retained report
  through the job API. Run starts now use `POST /zzrouter/v1/runs` with
  `environment` and `replace`. Remove `POST /zzrouter/v1/runs/load`.
  `zzrouter run --force` selects the first model match and `--replace` replaces
  the run. Starts with different settings return `409 run_settings_differ`
  when replacement needs to be requested or a conflicting start is already
  in flight. Starts that need explicit placement return `400 run_node_required`.
  vLLM checks its startup fraction and an independent per-GPU hold when
  `kv-cache-memory-bytes` is set. Expert launches can use `memory-admission: report`
  to report a memory-fit refusal as `admission_warning` and skip idle reclaim.
  Provider schemas use `observe` in place of `runtime.activity_probe`. Run
  snapshots expose `requests_admitted` after the first lease grant. Admission,
  node metrics and calibration share one resource snapshot. Apple Silicon
  node views show the unified pool's actual available memory. Native node RAM
  samples omit used memory because the OS reader derives it from availability.
  These changes introduced cluster protocol 26. Upgrade the coordinator and all
  workers together.

- Keep running worker models eligible for route selection when their GPUs
  have little free memory. The serving node handles memory admission for new runs.

- Enable model pricing by default. An explicit `models.pricing.enabled: false`
  in `node.yaml` still disables it.

- Remove `POST /zzrouter/v1/state/snapshot` and `POST /zzrouter/v1/state/restore`; retire `POST /zzrouter/v1/keys/reload` with `410 Gone`.
- A key or team request cancelled before its write changes nothing, and a change that would leave a record the node cannot load (such as a key with an empty name) is refused with `400`. Rotating a key now updates its `updated_at`. Key descriptions are now saved.
- A worker opens no access store: only static installation keys (node.yaml or environment) authenticate on a worker. A node whose role crosses the coordinator boundary while it runs now exits, so its service manager restarts it in the new role.
- Access records and the access history now live in one SQLite database on the coordinator, `access/access.sqlite`, beside the store marker `access-store.json`. A change and its audit event commit together. `keys.yaml`, `teams.yaml`, `access/people.json` and `audit.jsonl` are no longer read and are not imported, so an existing development installation starts at owner setup. Those files, with `access/people.json.lock`, still hold key and password hashes, and `keys.yaml`, `teams.yaml` and `audit.jsonl` still travel in offline backups: delete them.
- An `expires_at` sent with a UTC offset is returned in UTC (the same instant).
- A key, team or people change answers `503 access_store_busy` with `Retry-After` when another process holds the access database past the busy timeout; nothing is changed.
- The node refuses to start when its access database is missing while the marker exists (`missing`), cannot be read (`unreadable`), was written by a newer release (`schema_newer`) or fails its checks (`integrity_failed`), which include holding exactly the schema objects the release creates (an index another tool added, or the statistics `ANALYZE` adds, refuse the start); the final log line names the reason and the next action. A store that can no longer vouch for its records after startup answers `503 access_store_failed`, finishes the requests already in flight, up to the normal shutdown drain time, and then exits so its service manager restarts it.
- Remove env-backed app keys (`key_env`). Browser sessions and delegated OAuth access bound to an app key before this release stop resolving; sign in again.
- `GET /zzrouter/v1/access/audit` reads the database: `data.skipped` is removed, and a cursor survives restarts.
- `GET /zzrouter/v1/access/audit` filters by `actor`, `subject`, `action`, `since` and `until`, and System → Access history offers them; an unknown, repeated, empty or over-long parameter is refused with `400`, and a cursor sent with other filters with `409`. Pages run newest first by event time.
- Offline backups (`zzrouter-node recovery backup`) carry a consistent, checked image of the access database instead of its files: after a crash the image holds exactly the committed changes, and nothing under `access/` travels as a file (`access/people.json` no longer does either). A store that will not open stops the backup with its reason and writes nothing. A failed or interrupted backup leaves neither the archive nor the exported key: temporaries live in `.tmp` directories beside the outputs, which move into place last, and Ctrl-C or a service stop cancels any recovery command and removes its temporaries; a second Ctrl-C ends it at once. An interrupt during the check that follows a backup says the archive was written but not checked. Bundles name a `profile` (`installation`, or `database` for the image alone) and describe the image in `store`; `recovery check` checks the image's integrity, every access record and its schema objects (an extra trigger, view or index is refused), extracting it into the system's temporary directory, and reports a refused image with advice about the archive, never about the installed store. `recovery restore` prepares the staged image, so a staged restore signs everyone out: sessions, delegated tokens and app-key references issued before it stop resolving once it is in place, while passwords and app keys keep working. The commands print the profile and the store's identity.
- `zzrouter-node recovery backup --profile handoff` (experimental) writes a third bundle profile, `handoff`, from a stopped coordinator: what a new coordinator needs from the old one and nothing of the old machine. It carries exactly the access database image, the provider tree's settings, ownership receipt, definitions, schemas and assets, model groups, spend, pricing overrides and the encrypted provider connections, with the key exported separately; never `node.yaml`, dotenv files, OAuth state, cluster trust or identity, private keys, update or node state, provider installs or models. A file added to the configuration directory later does not travel, and the allow-list alone decides: a provider or asset named like a temporary, lock or PID file travels. Its manifest names the old coordinator's `source` and a `separate` list of what to move or recreate by hand (the destination's `node.yaml`, every environment variable including static keys and provider credentials, the external services provider definitions use, TLS material, provider runtimes and models, worker pairing), and has no `inventory`. A worker writes no handoff (`no access store`), and a link, or on a case-insensitive filesystem a case variant of a carried file, where the node would read provider state stops the backup instead of being left behind. `recovery check` refuses a handoff carrying any other entry, no provider definition (it has lost its provider tree), or a `source`, `separate` or entry name that is not short plain text, and `recovery restore` stages it with a prepared image. `--profile database` is refused: database bundles come from the running coordinator's backup API. Backup now applies the archive check's profile rules before it writes, so it refuses what `recovery check` would refuse instead of writing it.
- Creating a key with its personal team, deleting a key with its personal team, and issuing the owner setup grant with its workspace team each commit as one change: a crash or a failed write leaves neither half, so the startup sweep for orphaned personal teams is gone. `PATCH /zzrouter/v1/keys/{id}` with an empty `role` is refused with `400` instead of saving a key without a role.
- `POST /zzrouter/v1/access/recovery/local` takes the local proof in the `X-Zzrouter-Local-Proof` header and an empty JSON object as its body; a `proof` body field is refused with `400`. The route is unreleased, so the change is deliberate: use `zzrouter access recover-owner` from this release. Every refusal (wrong or missing proof, a peer address not assigned to the host, or an `Origin`, `Cookie`, `X-CSRF-Token`, `Sec-Fetch-*`, `Forwarded`, `Via`, `X-Forwarded-*` or `X-Real-IP` header) answers the same `403`, and the header is never forwarded to a provider or worker. Every coordinator now creates its local proof at start, including one with browser sign-in disabled. The route catalog reports such routes as `auth: local`; `zz_api` refuses them and the discovery document does not list them.
- A key or team request that is malformed in itself (an unknown `role` or `team_role`, a `reset_period` outside its values, an `expires_at` that is not RFC 3339, a team ID with the reserved `personal-` prefix, or a malformed route or provider policy) answers `400` before any check of existing records, never `404` or `409`.
- At start, a coordinator forgets the recorded spend (`spend.json`) of keys and teams its access database does not hold, such as a delete made just before the process died or a database from another time, so a key or team created later under the same ID starts at zero. Deleting a key or team now writes its spend purge to `spend.json` at once instead of within 60 seconds.
- `GET /zzrouter/v1/system/state` reports the coordinator's access store to administrators: its identity, revision and sequence, `ready` or `setup_required`, file and free-page sizes in bytes, and the integrity check run at startup, without querying the database or waiting for an access write.
- `zzrouter-node recovery inventory` prints `{"inventory": ..., "store": ...}`: the `store` section reports the access store as the check a backup runs finds it (`ready`, `setup_required`, `absent`, `in_use` while a node runs, `refused` with the reason, its evidence and next action, or `unknown` with the error when the store cannot be judged), its identity, and the online backups in `access/backups` with whether their manifests name a database this release reads (a listing failure is reported in `archives_error` beside the store's verdict), without migrating the database, following a link or touching a running node's store. The store section is printed even when the installation section cannot be read (`"inventory": null`), and the command then exits with an error. A lock file the account cannot open or write now reads as such, no longer as "installation is in use".
- A coordinator backs up its access database online: `POST /zzrouter/v1/system/state/backups` (an administrator, or the local proof in `X-Zzrouter-Local-Proof` from the installed host; empty JSON object; `Idempotency-Key` replays the original `201`) copies it at one committed revision while the node serves, checks the copy with SQLite's full integrity check, writes a `database` archive into the owner-only `access/backups` directory, records a `store.backup_created` access-history event and only then lists it. `GET /zzrouter/v1/system/state/backups` and `GET .../backups/{id}` (with the archive's SHA-256, `protected_until` and `expires_at`) read them, and `GET /zzrouter/v1/system/state` reports them in `backup_bytes` and `retained_copies`. Each backup is kept for 24 hours, then the three newest up to seven days, within 1 GiB; a failed or interrupted backup lists nothing and leaves no file, and the next start removes the temporary files a crash left and nothing else. New codes: `404 state_backup_not_found`, `507 state_backup_capacity_exceeded` (`capacity`: `byte_cap` with its figures, or `disk`) and `500 state_image_check_failed`. `recovery inventory` lists the same archives as the coordinator reads them: a file not named after a backup is no longer listed.
- Request principals of different kinds no longer collide. One function names the caller for idempotent replays, the access history, job creators and route claims: an app key by its ID, every other caller by kind, `static:<id>` for an installation key (as the access history already showed), `person:<id>` for a signed-in person, `local:operator` for the local proof. `POST /zzrouter/v1/keys` refuses an `id` containing `:` with `400`, and a database holding such a key refuses to open (`integrity_failed`). On the wire: the access history's `actor` (and the value its `actor` filter matches), a key's or team's `created_by` and `updated_by`, and a pricing override's `updated_by` read `person:<id>` for what a person did (was `<id>`); a route's `auto_owner` reads `static:admin` when claimed through the installation administrator key (was `admin`) and `person:<id>` when claimed by a person. Values stored before this release keep their old form. A key whose ID is `admin`, or a person's ID, no longer replays that caller's idempotent answers or appears as that caller in the access history.
- A request to an access store that is closing because the coordinator stops answers `503 service_unavailable` with `Retry-After`, no longer an unmapped `500` with raw text.
- `zzrouter access state export --output FILE [--backup-id ID]` copies an online backup of the access database off the running coordinator, as the installation account on its host (it takes a new backup when no ID is given): it refuses an output that exists or lies inside the installation, writes `FILE.partial` owner-only, checks the announced SHA-256, renames it, and removes the partial on a mismatch or an interrupt. It uses `GET /zzrouter/v1/system/state/backups/{id}/content`, which answers the local proof only (an API key or session alone is `403`; the route catalog marks it `local`, so `zz_api` cannot reach it), checks the archive on the file it sends from (`500 state_image_check_failed`, nothing sent: take a new backup and export that one), records one `store.backup_exported` access-history event before the first byte (`503` and nothing sent when it cannot), and sends the whole archive with `Content-Length` and `Repr-Digest`; `Range` is ignored. `zzrouter access recover-owner` shares the command's way of reaching the node, and both now say that the coordinator does not seem to be running on this machine when its local proof is absent.
- `zzrouter access state reset [--backup-id ID] [--yes]` returns a running coordinator's access records to the owner alone, as the installation account on its host: it takes an online backup unless one is named, previews the reset, prints what goes and what stays, asks for confirmation unless `--yes`, resets and prints what it did and how to undo it. One transaction removes every app key, every team but the owner's, every person but the owner, every grant and the onboarding progress, and records one `store.reset` access-history event; the owner keeps their ID and password under a new credential revision (their sessions end; sign in again), their team keeps its policy and spend, the access history is kept, removed keys stop authenticating at once and the spend of removed keys and teams is purged. Without an owner, everything goes and owner setup stays open. It uses `POST /zzrouter/v1/system/state/reset/preview` and `POST /zzrouter/v1/system/state/reset` (both `{backup_id}`), for the local proof only (route catalog tier `local`, so `zz_api` and MCP cannot reach them). The backup must be retained, inside its `protected_until`, and hold the current revision, at the preview and again when the reset commits; a reset sent twice is applied once. New codes: `409 state_revision_changed` (take a new backup and preview again; a reset already sent shows as `store.reset`) and `409 state_backup_unprotected` (the backup is past its protected window); an unknown backup is `404 state_backup_not_found`. To undo a reset, restore and activate the backup it names; the purged spend does not come back. The access history filter accepts `action=store.reset`.
- `zzrouter-node recovery activate STAGING [--dry-run] [--rollback]` publishes a staged `database` bundle as a stopped installation's access store. `recovery restore --to` refuses a directory inside, equal to or holding the installation. It checks the staging directory (outside the installation) against its staging manifest, the image as a start would, the store identity (an installation with a store marker or a database takes only its own store ID; a fresh one takes any), and that the staged generation is neither the live store's nor one whose rollback directory still exists, refusing with a closed reason and the next action and publishing, replacing and creating nothing; `--dry-run` runs the checks alone. The database published is the copy whose SHA-256 is the one checked. On Unix, `recovery inventory`, `backup`, `restore` and `activate` refuse unless they run as the owner of the installation's configuration directory, or when `--dir` names a link (`not_owner`, naming the command to repeat under `sudo -u`): the service account controls that directory, so a privileged process acting there could be steered outside it. Windows checks no owner. The replaced database and store marker are kept in `rollback/<generation>/` in the configuration directory until the operator deletes them, never backed up, and listed in `GET /zzrouter/v1/system/state` `retained_copies` as `activation_rollback` (with `pending` for an activation that did not finish, and `retained_copies_error` when they cannot be listed, the store's state still answered) and in `recovery inventory`'s store section under `rollbacks`; the staging directory is removed. A crash or an interrupt during an activation leaves `recovery-activation.json`: the node, `recovery backup` (every profile), a privileged update run (before it installs anything) and a rerun that cannot finish refuse with `activation_incomplete`; running the command again finishes it, and `--rollback` restores the replaced files byte for byte (refusing, with nothing changed, if its rollback directory was deleted after the replacement; finishing then says the previous store was not kept), removing the `access/` and `rollback/` directories the activation left empty; `recovery inventory` reports `activation_incomplete` above every verdict on the store, which keeps its reason. Neither the marker nor a rollback directory travels in an installation bundle.
- `zzrouter-node recovery activate STAGING --source-stopped [--replace] [--dry-run] [--rollback]` (experimental) activates a staged `handoff` bundle on a stopped destination: the source coordinator's access database, then, in name order, every configuration file the handoff carries, every file the destination holds where a handoff carries one (removed when the handoff lacks it), and the exported key at the default key location, through the same activation marker, rollback record and rollback directory (`rollback/<generation>/files/`) as a database activation; a rerun finishes it as first planned and `--rollback` restores the installation byte for byte while the marker exists, refusing before it moves anything when something it must put back is gone. Published files and directories get the mode the node's own writers give them. Nothing else in the provider tree is touched, and `node.yaml`, the dotenv files, CA, identity and OAuth state never are. It refuses, with nothing written: without `--source-stopped` (`source_not_stopped`; zzRouter never probes the source), on a destination that would not start as a coordinator or is still paired (`not_coordinator`), when it would replace or remove anything the destination holds without `--replace` (`replace_required`, naming each item), when an explicit credential `key_file` is not the handoff's key (`key_mismatch`), when a link or a file in the way lies on a path it would write (`unsafe_path`), and when the staging directory lacks the exported key or an entry differs from its manifest (`staging_invalid`). The activation and its dry run report, never rewrite, route replicas with no node or pinned to the source's name, and providers the source had enabled for itself (`nodes.<source>.enabled`, which a node with another name does not inherit), each with the `zz_*` call that fixes it once the node runs; provider `nodes.<name>` entries are left as they are. A start, an activation and a rollback refuse a corrupted activation marker (a generation that is not a canonical UUID, a target name that leaves the installation) with `activation_incomplete` before anything moves. `recovery restore` of a handoff names the activation command. `zzrouter-node config init`, `config reset`, `config providers` and `providers enable|disable` refuse with `activation_incomplete` while an activation is incomplete.

- Expand shortened OpenRouter descriptions on demand from the public model page.
- Render model-card Markdown and safe links across Discover, and show the
  provider's model metadata, pricing, capabilities, and repository files.

- Give the Overview map more space on desktop and mobile, lock its zoom, and
  remove the completed onboarding card.
- Confirm provider and model eligibility before offering download targets. Label
  unavailable runtimes and keep route, run and update choices tied to live node
  observations.
- Group Discover catalogs by availability. An unavailable cloud catalog or
  bookmarked model links to setup and can refresh provider status in place.
- Show Ollama tag inputs and MLX badges in Discover. Check the selected tag
  against running Ollama providers on healthy nodes before download review.
- Group discovery search and sort above compact model rows with descriptions,
  registry dates, version counts, and color-coded capability tags.
- Keep short Chat exchanges fully visible with a smaller composer and tighter
  message spacing. Preserve independent transcript scrolling, and use an inline
  send control on short screens so replies stay readable.
- Send explicit console Chat output limits as `max_completion_tokens` and let
  model tests inherit generation defaults, avoiding rejected legacy token limits
  and forced 32-token truncation on reasoning models.
- Simplify cloud model registration into Add cloud model and Try in Chat, using
  the existing deployment and model APIs. Show coordinator connections instead
  of worker counts on cloud provider cards, and let administrators test saved
  credentials without entering or exposing them again.
- Remove console Origin, Referer and fetch metadata from browser-authorized
  upstream requests, preventing cloud providers from treating routed Chat as
  direct browser access. Keep ingress session, origin and CSRF enforcement.

- Expose owner password recovery through `zzrouter access recover-owner` and
  align console help with the user-facing CLI. Preserve local recovery authority
  and the existing API without invoking the internal node executable.
- Serve console assets from the embedded inventory, preventing missing modules
  from leaving the browser on the opening screen. Keep exact routes and existing
  coordinator and browser security boundaries.
- Report oversized streamed uploads as 413 with the actual configured limit.
  Reject declared oversized bodies before forwarding, preserve CORS on refusals,
  and share request IDs and API-version headers at each server's entry point.

- Correct cloud inference paths through shared backend resolution, including
  Gemini and Bedrock, and preserve routing overrides during configuration upgrades.
  Declare Gemini embeddings and report unavailable model catalogs and connection
  probes without issuing unsupported requests or claiming verified credentials.
- Preserve supported native options through Responses and Messages translation,
  map equivalent reasoning and output controls, and refuse unsupported behavior.
  Accept text and token batches on Completions. Keep token-count probes bounded
  and apply the existing realtime access policy to session-token helpers.
- Keep Ollama blob checks, uploads, pulls and model creation on the selected
  worker through streaming mTLS forwarding. Reject conflicting or invalid node
  selectors before mutation.

- Add definition-driven provider operation discovery and exact-run JSON
  diagnostics through shared REST and MCP interfaces. Publish native and routed
  connection metadata with existing visibility rules, listener scope and no
  credentials. Preserve rich JSON inference inputs in user MCP tools.
- Require administrator authority for native Ollama mutations and bind stored
  Responses to the originating caller, provider connection and run. Refuse stale
  origins instead of selecting a replacement. Provider metadata and worker
  ownership require cluster protocol 25 on all peers.
- Include known local upstream URLs for live process providers without listener
  declarations, while preserving unknown binding and authentication evidence.
  Recognize worker-only Ollama enablement on the native API. Keep inference
  provider and download registry selection separate in the CLI, and preserve
  canonical worker names when following model launch jobs.

- Prepare protected provider credential storage automatically under the node account,
  preserving explicit key custody and refusing missing-key recovery shortcuts.
  Show authoritative team impact across people, app keys and pending enrollment,
  and serialize shared-key creation with team deletion.
- Separate MCP browser sign-in from API-key client setup and show local-only sharing
  readiness before invitations. Add administrator access history backed by committed
  account events and bounded audit pages.
- Add local installation recovery inventory, offline backup/check and restore into
  new private staging directories. Keep protection keys separate, validate authority
  snapshots through their owners and preserve explicit external-data requirements.
  Use one configuration root for `start --dir` and fence startup against backup.

- Publish settled provider installation state before completing its job, including
  rollback and panic recovery. Preserve console editors across ordinary coordinator
  restarts and permission refusals, while still clearing changed browser authority.
  Collapse completed onboarding into a compact confirmation. Activate Linux bundle
  upgrades in one installer run and verify the running version on every platform.
  Keep activity labels from remaining active when an observation expires during rendering.
  Refresh provider cards and details from the same inventory, cancelling obsolete
  reads so switching panels cannot restore an older enablement count.

- Make additional compute nodes optional and guide their setup from the console
  with OS-specific installation and pinned pairing commands. Preserve the chosen
  computer through provider setup, model downloads and Chat. Use cluster listener
  addresses independently of console access; distinguish expired pairing from
  uncertain certificate delivery and support native worker role/port selection.
  Select automatic worker pairing addresses from the route to the coordinator,
  preserving explicit network settings on machines with multiple IP addresses.
  Discover supported macOS Python installations without relying on a shell PATH.
  Include model catalogs for providers enabled only on workers and keep pairing
  completion usable while the first node observation is pending.
  Apply selected Ollama version tags before download planning, presence checks
  and worker admission, keeping console and TUI selections consistent.

- Add local owner and invited-person accounts with password sign-in, recovery,
  session revocation and inherited team access. Reuse the existing OAuth session
  engine and policy enforcement for human accounts, including inference quotas
  and usage attribution. Keep app keys and existing API-key sign-in compatible.
- Add trusted console entry from the CLI and TUI using a temporary code, a focused
  account setup flow, People side panels and a resumable getting-started checklist.
  Continue application OAuth connections through account sign-in and explicit
  consent. Add reviewed pairing documents for connecting another computer.
- Unify installation credential ownership and release staging across platforms.
  Preserve existing configuration, credentials and service definitions; validate
  artifacts and supported installation layouts before changes. Add native macOS
  and Windows packaging recipes and a persistent Windows console shortcut.

- Simplify TUI parameter editing around scoped overrides and changed-leaf
  patches. Protect drafts and pending writes, reject obsolete replies, and
  require refresh after uncertain outcomes. Share responsive tables, forms,
  popups and shortcut help; add provider search and local/cloud/node filters,
  hide disabled providers by default, and confirm provider removal.

- Carry the double-Z brand into CLI help, the TUI and the project README.
  Use the ASCII logo in CLI help and animate the double-Z symbol in the TUI
  welcome. The TUI uses a single-line wordmark during navigation and in small
  terminals.
- Add the double-Z console logo, matching color and monochrome assets, and a
  browser icon. Pair the symbol with Router without repeating the ZZ lettering.
- Add browser-local Claude Web and Claude Code light/dark console themes, with
  Claude Web as the default. Apply shared semantic colors to every view and the
  network graph while preserving drafts, map position and health status colors.
- Simplify console editors and provider job tracking through their shared
  lifecycle owners. Restore editing after definite request refusals, protect
  Cancel with draft confirmation, remove unused TUI form widgets and eliminate
  circular view imports. The install API now supplies script exports or refusal
  reasons to both interfaces, preserving hidden execution requirements.
- Complete console management with model discovery, exact-node testing and
  downloads, provider install plans and service controls, scoped runtime
  parameters, logs, pricing overrides, software updates and guided setup. Reuse
  coordinator APIs and shared side panels; preserve partial/uncertain outcomes,
  sensitive data lifetimes and explicit operation identities. Add an exact-tier
  parameter read alongside the compatible existing API.
- Add `zzrouter console` and a top-level TUI console launcher with URL-only and
  headless modes. Move interactive team policy editing to the console, retain
  inherited policy summaries in the TUI, require explicit shared teams for new
  keys and keep existing individual quotas read-only during ordinary edits.

- Add console Chat for user and administrator sessions: model/route selection,
  system prompts, sampling/output limits, optional node selection, streamed
  Markdown, reasoning, response statistics, regeneration and Stop. Reuse the
  inference API and server access/quotas, with scoped browser authentication and
  cancellable session-bound transport. Bundle AI SDK 7 and assistant-ui locally.

- Simplify provider setup with direct credential entry, separate Test connection
  and Save and enable actions, and Show/Hide for newly entered keys. Keep save-only
  and credential removal under Advanced settings, provide actionable test errors,
  and allow saved credentials to be enabled without re-entering them.

- Integrate overview memory readings into clickable compute-node cards, hide
  disabled provider branches and remove unavailable activity text from the map.
  Workloads skips nodes reported offline with a compact summary, resumes reads
  after recovery and keeps unexpected read failures visible.

- Add measured node memory and expiring activity indicators to the console
  Overview, plus a Workloads view for runs and installation/download jobs.
  Use the shared side panel for exact-node start/stop, previews and read-only
  recovery after uncertain writes. Preserve authenticated observation age and
  unknown measurements across worker health reads; show provider lifecycle and
  structured failure diagnostics without duplicating API policy in the browser.

- Align all console views around selection, read-only details and explicit editing
  in one nonmodal side panel. Share creation and Save/Cancel controls, preserve
  drafts and list/map context, and read current state after saving. Add consistent
  mobile panels, keyboard selection and an integrated client connection guide.
- Bind forwarded model requests to their trusted provider identity, rejecting
  contradictory model qualifiers before worker dispatch. Require cluster protocol
  23 on every node so older workers cannot bypass team provider restrictions.

- Add a console Routes workspace with destination editing, team assignments,
  shared-policy previews and conditional saves. Teams can permit direct models,
  assigned routes only, or no inference; keys inherit the policy. Enforce exact
  route identity, destination permissions, expiry and opaque-operation refusals
  in Go. Publish permitted route aliases consistently across OpenAI and Ollama
  discovery. Reuse live routing strategies and quota checks for read-only previews.

- Redesign console Keys & teams with searchable lists, right-side editors,
  explicit team selection, inline team creation and visible inherited access.
  Add enforced All/Selected/None provider policies with Local and Cloud provider
  pickers and optional model narrowing. Teams own provider permissions and usage
  limits; keys select a team and preview inherited rules. Show shared USD budgets
  with recorded usage, reservations, remaining allowance and UTC reset, retaining
  existing individual key limits read-only. Align form controls and action rows.
  Reject invalid persisted team policies at startup and retire active provider
  browser sessions when their team provider policy changes.

- Add a clickable console topology for clients, coordinator, compute nodes and
  cloud providers. Show the coordinator's compute role without double-counting
  machines, prioritize local providers, edit per-node provider enablement and
  guide node pairing. Show bounded authenticated client activity separately
  from owned MCP authorizations, with explicit observation timestamps. Use
  bundled Cytoscape.js and ELK for a zoomable topology, larger status dots,
  provider identity marks and a right-hand details panel that keeps the map
  interactive. Show each node's local-provider branches by default, with details
  scoped to the selected provider and machine. Preserve zoom during refresh,
  keep selected icons visible beside details and offer an accessible list view.
  Improve fitted text with larger clickable labels and layout space measured
  from wrapped names. Label clients explicitly with their observed key names.

- Open the zzRouter console when browsing the server root. Preserve Ollama
  client handshakes and JSON discovery without showing compatibility text to browsers.

- Use Go 1.26.11 and patched shared-library networking dependencies. Keep caller
  credentials off internal log forwarding, acknowledge committed token/key
  writes on directory durability warnings, and isolate OAuth admission budgets
  and retained state. Guard terminal navigation while durable writes are pending.

- Select optional release-curated source dependencies through the existing
  verified install plan, hash-pinned environment and activation rollback.
  ComfyUI offers its release's Manager libraries; selection does not enable
  Manager. REST, MCP and guided installation preserve the same selection.

- Support managed ComfyUI on Apple Silicon through the existing install, upgrade and run APIs. Verify native PyTorch MPS execution, admit reservations against freshly available unified RAM and preserve shared-pool commitments without inventing GPU attribution or freed memory. Linux and Windows effective recipes remain unchanged.

- Select OS-specific companion builds and fixed verification checks through managed Python recipes. Add PyTorch MPS verification and environment observations while retaining existing platform index settings. GPU prerequisites can select a vendor per OS. Raise cluster current/minimum from 20 to 21; upgrade coordinator and workers together.

- Declare required mutable data subfolders through runtime config and create them in the existing managed installer. Initialize ComfyUI custom_nodes on fresh installs and upgrades without changing model ownership or dependency recipes.

- Keep launcher lifecycle pipes out of child stdin, preventing native Windows Python startup from blocking while preserving file and terminal input.

- Let provider installs use their operation deadlines without a competing 30-minute job silence limit. Preserve explicit cancellation, shutdown, custom inactivity policies and terminal retention.

- Complete missing wheel hashes during managed dependency resolution, including metadata-only PyTorch index results. Preserve complete plan validation, hash-required installation and cancellation cleanup.

- Support managed ComfyUI on Windows/amd64 through existing install, upgrade and run APIs. Add service-visible Python discovery, Windows CUDA library observations and safe console launcher relocation. Select platform-specific package indexes before tier merging, preserving Linux effective recipes. Raise protocol current/minimum from 19 to 20; upgrade all nodes together.

- Refresh the managed ComfyUI source archive from 0.40.0 to 0.44.0 for the existing Linux API upgrade. Preserve SHA256 verification, hashed dependency resolution and transactional payload activation.

- Query ComfyUI templates by catalog date, text and open-source metadata with sort/order and limit/offset pagination. Align registry model search parameters, apply cloud/Ollama sorting before pagination, honor HuggingFace offsets through cursors, and refuse unsupported criteria. Preserve source-specific dates and existing defaults.

- Make all cluster connections coordinator-initiated. Replace worker callbacks with typed held polls, pinned coordinator-driven enrollment and checked coordinator-relayed model uploads. Preserve domain publication barriers and existing jobs. Raise protocol current/minimum from 18 to 19; upgrade all nodes together while retaining CA and identity state.

- Preserve catalog publication when a memory eviction changes a model's serving state but its stop fails. Keep unconfirmed stops separate from successful eviction receipts and reclaimed memory.

- Publish failed install-smoke admission effects after rollback and installer unlock. Preserve cancellation after an earlier busy retry so a later model eviction cannot be hidden as a skipped smoke.

- Complete isolated node-scoped runs without unrelated model-catalog publication. Preserve publication barriers for model runs and collateral model evictions, including failed or cancelled admission. Publication failures retain run status and job identity.

- Refresh resource evidence through the existing collector and authenticated health cadence, independently of worker callbacks. Add conditional node-inventory reads with full-response ETags and safe reuse of the existing published catalog.

- Update a worker's runtime coordinator endpoint when pairing commits, so reverse catalog publication and certificate renewal work without a node restart. Preserve launch-job failure when publication fails.

- Add read-only ComfyUI template retrieval for passing the exact UI graph to the existing dependency resolver and native frontend. Distinguish unverified, supported and unsupported model provisioning, and report missing model declarations with a closed error code. Large MCP reads retain their response limit without admitting downloads. Execution remains in ComfyUI's native frontend/API.

- Preserve full-width integer and decimal JSON values in generic MCP API replies and ComfyUI workflow reads, avoiding rounded widget seeds during client handoff.

- Allow GitHub release-asset redirects in managed provider installs, fixing blocked Windows llama.cpp downloads while retaining provider origin pins and redirect validation.

- Resolve ComfyUI template dependencies by official ID or title, including nested subgraphs, and download missing models through existing worker jobs. Add searchable template catalog discovery to REST, CLI and generic MCP tools.

- Add an embedded coordinator browser console at `/console/` for provider and
  Hugging Face credentials, named keys, shared teams, owned MCP grants and
  effective settings. User keys see their own access and usage. The console
  reuses existing services and declared connection fields, distinguishes Test
  from Save and reports partial outcomes. Session/form lifetimes, same-origin
  CSP and session-bound CSRF protect browser changes; no frontend build service
  or browser credential storage is introduced. Unchanged focus checks preserve
  credential forms and one-time keys, while pending writes guard navigation and
  interrupted writes retain a generic outcome warning.

- Share protected credential storage, OAuth/session/grant mechanics and durable
  file ownership through the common Go library. Add coordinator connection
  operations for all supported clouds and optional Hugging Face tokens, with
  declared forms, revision checks, explicit external ownership and safe status.
  Managed storage requires a separately provisioned startup encryption key.
  Add browser session and owner-scoped connection APIs without extending MCP
  token audiences. Browser cookies are removed before upstream forwarding.

- Move discovery normalization, Ollama tags and Hugging Face variant grouping
  behind typed coordinator contracts. Terminal search uses cancellable requests
  and generation checks; multi-node downloads retain deployment and job IDs.

- Add default-enabled self-contained OAuth browser login for coordinator MCP clients.
  Codex, Claude Code and other OAuth-capable clients can configure a server URL
  and authorize in the browser. Connections retain live key/team permissions
  and quotas, survive restarts, rotate refresh tokens and can be revoked
  individually. Localhost works without configuration at the node port. Set
  `auth.oauth.issuer_url` for remote HTTPS access, or `auth.oauth.enabled: false`
  to opt out; existing API keys remain supported. OAuth tokens are restricted to their MCP resource and never sent
  to providers or workers.

- Add a coordinator-only `/inference/mcp` endpoint for user keys. Its model,
  chat and embedding tools call the existing `/v1` handlers, preserving model
  access, quotas, attribution and routing. The admin MCP remains at
  `/zzrouter/v1/mcp`; each endpoint accepts only its own key role. MCP forwards
  only the credential accepted at ingress when clients send multiple key
  headers. Cloud and external run previews now return 400
  `run_preview_not_applicable` instead of failing while building a nonexistent
  local command.

- Record a cancelled served load's shutdown cause before removing its run,
  including when shutdown has claimed the stop but has not cancelled the run
  context. Ordinary process starts racing a stop retain the retryable stopping
  outcome.

- Builds on Go 1.26.10, which distrusts compromised intermediate certificates
  in the standard library's crypto/x509 (GO-2026-6809, reachable through
  cluster certificate verification).

- Return HTTP 400 for invalid launch parameter keys and control characters in
  parameter or environment values.

- Validate launch parameter keys with the shared run-parameter rule: start with
  a letter, followed by letters, digits, hyphens or underscores.

- Retain finished jobs for 24 hours after completion or their latest ID hand-out,
  whichever is later, using the same window as idempotency replay. Replay starts
  at request arrival, and warm run reuse extends the existing job's retention.
  Reuse checks liveness and renews retention atomically. Unavailable job IDs
  are omitted, and a missing auto-deploy job returns 503 with outcome guidance.
  Sparse terminal event rings release unused slots while keeping every event.
  Terminal REST, SSE and MCP job views expose `expires_at`; reads enforce it
  before cleanup. Job-not-found hints name the outcome tool for each known kind.
  Jobs disappear on restart; persisted, count-bounded update rollout outcomes
  survive and are included in `zz_update_status` without an expiry. Cluster
  protocol advances to 18/18; upgrade every coordinator and worker together.

- Check replacement memory by asking ordinary admission what it would answer
  after the stop. Simulate the old run's processes and commitments away, credit
  its release bound per device, and preserve other runs' commitments, including
  ComfyUI reserves. Pins and activity do not reduce the bound. A 409
  `out_of_range` refusal keeps the old run and reports `kept_run` and
  `credited_mib` only for kept runs. Free-memory refusals describe free memory
  and holders after the simulated stop; sized-context and weights refusals
  report zero credit and use their budget hints; fresh weights refusals retain
  their holders hint. Free-memory hints explain how to lower the request or stop
  other holders; stop `kept_run` first only for `other_or_untracked` holders.
  When holders show `unused_commitment_mib`, only stopping those holders helps.
  The pure run policy selects idle victims, with one shared admit, reclaim once
  on the refused device, admit again rule for simulation and execution.
  Commitment-only layers and unified refusals select only victims whose unused
  commitments provide relief, skipping process-only holders. All refusals skip
  zero-relief candidates, including free-memory holders with unknown process
  size. A second pre-check refusal keeps the old run and evicts nothing.
  Processes inside the release bound are removed from simulated holders.
  GPU-selection errors preserve the run when ordinary admission refuses, with
  the same 503 class; layers and
  unified launches without commitments retain their ordinary admission when
  observation or selection is unavailable, fresh starts included. Snapshot
  failures and unbudgeted engines keep stop-then-admit. Failed process
  listings and unknown used memory on the refused device do so for free-memory
  refusals; commitment-only and intrinsic refusals preserve the old run
  whatever the bound. Commitment-only refusals report zero credit when the
  release bound is unknown. Auto fractions report the free memory needed for a
  positive rounded fraction. Recovery targets attributed holdings only;
  cancellation aborts, and timeout continues to fresh admission. A late steal
  may still refuse, retaining the pin record without claiming a run was kept.

- Stop node-owned engines in parallel with one SIGTERM per process group and a
  full run budget after HTTP drain. Signal runs before joining existing idle or
  replacement stops, then signal late registrations without waiting for earlier
  stops or retrying failures. Join concurrent API stops, keep pins and
  served models, and bound worker refresh shutdown. Cancellation before the stop
  claims the run abandons the stop; after the claim, caller cancellation
  preserves grace and registry cleanup. Node stops bound grace by the run budget,
  including stops already in progress. Termination and reaping share one stop
  budget, including a process whose PID is recorded during the stop. Node shutdown
  reserves time for force wait and cleanup after the run deadline. Served-model
  stops use the load readiness window plus cleanup so a loading model can finish
  and unload; node shutdown still caps their drain. Failed reaper drains retain
  the run's key and port. Background starts follow server cancellation;
  node-started daemons stay up through drain and runs, then stop in parallel with
  a separate grace and escalation budget, followed by final subsystem teardown.
  Systemd keeps stop settings solely in a drop-in with
  `KillMode=mixed`; the privileged updater installs the drop-in on its next
  update, or immediately via `sudo zzrouter-node update enable --restart=false`.
  Launchd's installed plist carries the derived stop timeout. Drop-in installation
  failures warn in update status and logs while updates and rollbacks continue.
  Uninstall removes the stop drop-in while preserving operator files. On Windows,
  caller cancellation after the stop claims the run also preserves grace and
  cleanup; stdin signalling, Job Objects and the leader-only wait remain.

- Declare new engine flags in an operator-owned `schema:` block without a
  zzRouter release. One parameters PATCH or `zz_params_set` can declare and set
  a flag atomically. Accepted shapes carry `operator: true`; GET `/schema` and
  `zz_params_get` report refused entries or fields in `problems`. Operator enums,
  ranges and descriptions survive a later release declaring the same key.
  Declarations reject invalid flag names, reversed ranges and keys shipped only
  under endpoint overlays, keeping those endpoint shapes intact.
  Writes refuse newly invalid configured values, including concurrent narrowing
  or deletion; existing release problems allow unrelated edits. Reconciliation
  and provider sync preserve the block. Cluster protocol advances from 16/16 to
  17/17 because older strict loaders reject it. Upgrade every coordinator and
  worker together using the maintenance procedure in `docs/protocol_versioning.md`.

- Resolve endpoint parameter overlays consistently in reads and PATCH replies.
  Plain reads work on embeddings-only providers; named views use launch endpoint
  admission, endpoint asset digests and run names in refusals. PATCH replies
  select the one endpoint written unless overridden. Unknown overlay names are
  refused at every tier, including environment-only overlays, before persistence.
  A misspelled overlay name in a provider file now stops configuration loading,
  like other strict-load validation failures.
  `providers resolved --endpoint` exposes the same view, and `zz_params_get`
  lists only additional endpoint keys in `endpoint_parameters`.

- Select engines by model architecture as well as format. A declared architecture
  shadows format-only providers; explicit model assignments still win. GGUF shard
  1 supplies `details.family`, ahead of Hugging Face metadata. Incompatible deploys
  return `architecture_unsupported`. Architecture capabilities require upgraded
  coordinators and workers together.

- Share MCP server configuration, schemas, errors and HTTP transport through
  `common/mcp`. Keep tool registration contracts, REST dispatch and authorization
  in zzRouter.

- Share artifact delivery, verification, extraction, link activation and release
  packaging through `common`. Keep service privileges, launcher pairing and
  rollback history in zzRouter. Pin the private Apache-2.0 `common v0.3.1`
  release without a sibling checkout. Source builds require authorized Git
  access; CI uses a read-only repository key and does not publish module caches.

- `pinned_version` on an on-demand or external provider is one pin for every
  node. A pin sent with `?node=` to a worker used to land in that worker's copy
  of the coordinator's provider tree and be put back by the next sync. The
  coordinator now records the pin and the sync carries it; a pin sent with
  `node` answers 400 `pin_is_cluster_wide` and writes nothing. A body that
  also sets `enabled` still applies the enable to each node it names. Cloud
  providers and registries keep a pin per node.
- `service/start`, `service/restart` and a restarting `service/apply` answer
  202 with a `svc_` readiness job instead of waiting up to 30 s for the
  endpoint. Through the coordinator that wait always lost the 30 s forward
  deadline, so a start that succeeded answered 502 and a retried restart killed
  the warming daemon. The job ends done on the endpoint's first 200, or failed
  on an exit after the start, on `service/stop` or disable, on cancel (which
  stops the service) or on shutdown; it sets no deadline and its heartbeat
  reports `running` and `pid`. `service/status` names a live job in `job_id`,
  and a start or restart while one is live returns it. Refusals stay
  immediate; stop, and an apply without a restart, still answer 200, and the
  apply body drops `healthy`. A stop or restart zzRouter commands through
  systemd, launchd or NSSM is no longer recorded as an unexpected `last_exit`.
  Only `DELETE /jobs/{id}` stops a run or service now: a job reaped for
  inactivity no longer stops the run it was watching. The coordinator relays
  either answer, so the cluster protocol is unchanged.
- A provider enabled on a worker, by install, uninstall or
  `PATCH /zzrouter/v1/providers/{name}?node=...`, stays enabled: the
  coordinator's next provider sync used to put its own value back. The choice
  is now the node's, recorded by the coordinator as `nodes.<node>.enabled` over
  the provider's top-level `enabled`, which remains the default for nodes that
  have not chosen. Every enable through the API or `zzrouter-node providers
  enable` is now the node's own, including on the coordinator and standalone
  nodes, so a coordinator install no longer enables the provider on workers;
  on a worker the CLI refuses and names the coordinator request. Cloud
  providers and registries, which sync never carries, stay each node's own. A
  choice recorded but not yet delivered answers 503 `provider_sync_pending`; a
  worker relays the coordinator's status and code instead of a 500. A worker's
  finalization succeeds once the sync carrying its choice has reached it, and
  no longer waits behind another worker that is slow to answer: the provider
  sync's protocol probe no longer holds a push slot. Ollama auto-enable on a
  worker cannot record its choice at boot, before the worker reaches its
  coordinator; install it or enable it with `?node=`. Cluster protocol
  advances from 14/minimum 13 to 15/minimum 15: upgrade every node together.
  See `docs/protocol_versioning.md`.
- Retain engine-reported cache observations on REST runs and both `zz_runs` modes:
  per-pool KV tokens, optional pool count, slots, context, explicit sharing and
  fractional concurrency. Capture provider-declared startup summaries without
  changing readiness or launch decisions; omit absent or ambiguous KV evidence.
  Invalid optional cache-log declarations warn without blocking launches or
  provider synchronization. Extend the agent campaign's grounding and source
  attribution, including shared-slot overclaims
  and scheduler caps. Optional observations keep cluster protocol 14/minimum 13;
  older peers omit them correctly (see `docs/protocol_versioning.md`).
- A managed provider daemon now starts at boot when the host service-manager
  probe (nssm, systemd, launchd) answers slowly: the probe uses the provider's
  reconcile budget instead of failing after 3 s and waiting for the next 10 s
  services tick. A probe that cannot answer is an error naming the probe, never
  an absent service, and the resolved supervisor, including zzRouter itself, is
  remembered, so status reads no longer re-run host commands.
- Add a disabled, zzRouter-installable provider for Niko1221/Strata with
  managed service controls. Enabled external OpenAI-compatible providers now
  publish their `/v1/models` inventory in the catalog the way external Ollama
  providers already do, under the same `name@node` identity; zzRouter refuses
  to delete those provider-owned models. `service.manager: none` now selects
  zzRouter supervision. Strata Messages uses Chat Completions compatibility
  until its native tool-result image contract is verified. The
  cluster-internal wire schema is unchanged, so cluster protocol remains
  14/minimum 13.
- Explain unknown capacity assessments with thirteen closed causes and MCP next
  actions. Retain exact local weights rounded up to MiB on every status and
  independently known capacity on unknown rows, preserving fit and admission
  decisions. Retain vLLM Mamba-cache block counts and the logged sequence bound
  in actionable run/job failures. Add the evidence-checked explainable-fit agent
  campaign with owned-run cleanup. Cluster protocol advances from 13/minimum 12
  to 14/minimum 13: upgrade the coordinator first, then protocol-13 workers;
  older assessments normalize conservatively and protocol-12 peers must upgrade
  before rejoining. See `docs/protocol_versioning.md` for rollout instructions.
- Size supported HF hybrid attention and GGUF qwen35/qwen3moe models through
  the shared fit and admission path. Count full-attention KV, all expert weights
  and conservative float32 recurrent states using schema-declared row counts.
  Missing geometry/rows and hybrid placement across multiple devices stay unknown.
  vLLM hybrid models stay unknown (vLLM sizes its state pool by max-num-seqs).
- Share unified-memory detection across local inventory and legacy peer snapshots;
  remove the unused mesh HTTP adapter and broadcast serialization.
- `POST /zzrouter/v1/keys` checks the whole request before writing anything. A
  bad `expires_at` used to leave the key's personal team behind until the next
  restart, so a corrected retry with the same id answered 500 "team already
  exists"; a duplicate key id answered the same 500 and now answers 409.

## 0.2.3 (2026-10-16)

- Dependency updates: Bubble Tea v2.1.0, gRPC v1.84.0, Prometheus client
  v1.25.0, golang.org/x/crypto v0.58.0 and golang.org/x/net v0.61.0. The release
  workflow uses upload-artifact v7.0.2 and download-artifact v8.0.2.
- On Windows, stopping a process that has already begun exiting no longer
  reports a kill failure (TerminateProcess answers access denied while the exit
  completes).
- Cluster protocol 13 (minimum 12): upgrade workers to this release to get
  context-aware fit answers from them; older workers keep working and answer
  `unknown`.
- llama.cpp and the MLX vision runtime serve Anthropic Messages through the
  translator instead of their native endpoints, which mishandle images inside
  `tool_result` blocks (llama.cpp refuses the turn, mlx-vlm drops the image).
  Existing installs pick this up on reconcile.
- Cancelled Hugging Face downloads and peer sync publish retained manifest-only
  repositories as incomplete models before their jobs turn terminal. REST and MCP
  can list, repair or delete them. Deletion immediately refuses an active writer
  with 409 `download_in_progress`; completed catalog names stay unchanged.
- Capacity previews and launch admission share context-aware sizing: auto vLLM
  and MLX assess a declared 4096-token minimum; llama.cpp reads bounded GGUF
  geometry and native context, honors quantized KV and reports GPU or offload
  placement. MLX uses a release-owned 0.75 unified-memory fraction. Assessments
  include context and estimated affordability; unsupported evidence stays unknown.
  Native llama.cpp estimates beyond GPU plus RAM allow engine adaptation;
  numeric-context shortfalls still refuse launch. Schema-declared KV encodings
  include vLLM fp8, and bounded GGUF reads skip arrays in bulk.
  Fixed-budget failures refuse launch without eviction. Cluster protocol adds
  context evidence while retaining rolling compatibility with older workers,
  whose assessments degrade to unknown.
- Standalone provider install preflight reports unsupported OS or architecture
  as a failed `platform` check with a remediation hint, before host probes.
  Reports still return HTTP 200 and use the selected node's installer and requirements.
- Preview, start and cold inference refuse malformed or unreadable feature
  evidence with 409 `model_feature_evidence_invalid`, including when the optional
  runtime is absent. Missing or negative evidence still uses the base runtime.
- Phrase-based upstream `unsupported_input` classification requires an
  image-bearing outgoing request. Text-only errors keep their upstream status;
  classified relay codes and other failure classes are unchanged.
- Job cancellation stops local and worker-owned downloads. Downloads survive
  silent upstreams under their existing 48-hour deadline. Both TUI views and MCP
  use `job_id` for individual downloads; `deployment_id` still cancels all nodes.
  Cancelled jobs report `failed` with `meta.transfer_status: cancelled`. Completed
  files remain, unfinished catalog files stay pending for repair, and provider
  destinations remain reserved through cleanup.

- Chat accounting adds `usage.cost` and `usage.cost_details.upstream_inference_cost`
  when present, including upstream charges for BYOK requests with zero account cost.
  Explicit `usage.cost: 0` is authoritative; legacy `x_*.cost` requires a positive
  value. Later stream cost updates replace earlier costs. Client chat responses
  omit vendor accounting fields after metering, including when metadata is off;
  provider costs retain their precision in responses and inference logs.
- Spend-limited inference filters unpriced targets before dispatch and returns
  403 `model_unpriced` when none remain. Explicit zero overrides and recognized
  local engines remain free after monetary exhaustion. Admission and settlement
  share pricing lookup, and admitted rates survive live pricing changes.

- Upgrade: limited keys or teams routing to an external self-hosted endpoint
  without a managed lifecycle now receive 403 `model_unpriced` until an operator
  posts a zero (free) or real pricing override. Enable `models.pricing.enabled`
  in `node.yaml` and restart if pricing is disabled. For a free endpoint, replace
  `my-external-provider` with its configured provider name and run:

  ```bash
  curl -X POST http://localhost:9090/zzrouter/v1/pricing/overrides \
    -H "X-API-Key: $ZZROUTER_ADMIN_API_KEY" -H 'Content-Type: application/json' \
    -d '{"provider":"my-external-provider","model":"*","input_cost_per_1m":0,"output_cost_per_1m":0}'
  ```

  Use a concrete model ID and real dollar rates per million tokens when billed.
- Node health combines probe and dispatch evidence across mesh, inference, jobs
  and provider sync. Three consecutive transport failures fail fast; recovery
  uses the existing probes after a 30-second cooldown and two full successes.
  REST and MCP agree, with one missed full probe retaining dispatch grace.
  Public-only degraded and half-open recovery nodes receive no ordinary traffic.
  Caller deadlines and errors after response headers leave node health unchanged.
- Tools capabilities use model and serving-run evidence. Ollama preserves its
  capability list, llama.cpp reads the running chat template capability, and
  vLLM reports the switches its chat run launched with. MLX and cold launched
  models stay unknown. Only `details.features.tools: present` makes
  `/v1/models` `capabilities.tools` true; use `zz_chat` `probe: tools` to verify.
  Serving snapshots survive patches until restart, and groups include unknown
  replicas. Cluster protocol and minimum rise from 11 to 12 for strict provider
  schemas; upgrade every node together using the
  [protocol maintenance procedure](docs/protocol_versioning.md).
  Cloud and external models without present evidence now report `tools:false`;
  cloud models no longer claim `tools:true` by default. False means no evidence,
  not refusal, and does not prohibit tool requests.
- Compatible-node queries return confirmed model capacity fits and report per-node,
  per-provider `fit`, `no_fit` and `unknown` reasons in `metadata.assessments`.
  Run previews and MCP `zz_run_preview` expose the same capacity assessment without
  launching or evicting runs. Cached weights alone no longer imply compatibility.
  Downloads retain independent storage eligibility. Launch admission also refuses
  weights exceeding the engine's reachable memory with HTTP 409 `out_of_range`.
- Cluster protocol rises from 11 to 12, with minimum 11 retained for this optional
  assessment change. Old or missing worker evidence becomes unknown. A rolling
  upgrade updates the coordinator first, then workers to obtain capacity assessments;
  verify matching node/launcher bundles and node health after each update.
- Stopping a newly launched run no longer depends on reading its environment during
  exec. Shutdown, orphan cleanup and managed-daemon migration verify PID plus an exact
  per-platform start token: raw Linux start ticks, kernel creation time on Darwin and
  Windows. Legacy PID files retain marker-based ownership checks. Orphan records stay
  tracked after a refusal or termination error until a later pass confirms exit.

- Pinned process runs return after node restarts and self-updates, replaying their
  request overrides with current provider tiers. Stop a run to forget its saved pin.
- Interrupted registry downloads and peer syncs keep local model copies incomplete
  until their pending files arrive. MCP `zz_models` exposes `incomplete`; repair
  with `zz_model_download` of the same model to fetch only what is missing.
- `/v1/models` `capabilities.max_context_tokens` reports the context a running
  replica serves, worker runs included; it is omitted while no run reports one,
  and for a group when any replica's is unknown (a cloud replica always is).
- llama.cpp runs report GPU/CPU placement from weight buffers when CPU tensor
  overrides are logged, otherwise from layers. Managed logging includes placement.
  MCP `zz_runs` exposes `processor` and `context_length`
  so agents can identify CPU offload and reduce GPU memory pressure.
- Runs, previews and inference refuse endpoints the provider does not serve
  with HTTP 400, including Ollama reranking. A warm chat run cannot absorb an
  unsupported embeddings request. Model-group chains select the requested
  endpoint for warm runs and cold starts.
- MLX supports embeddings and reranking through mlx-vlm. Install it with
  `POST /zzrouter/v1/providers/mlx/install {"runtime":"mlx-vlm"}`, then start
  runs with `endpoint: embeddings` or `endpoint: reranking`. Deployments can
  provision the runtime with `features: [embeddings]` or `[reranking]`.
  Chat, embeddings and reranking runs coexist. MLX now declares Completions;
  llama.cpp and vLLM declare their rerank APIs.
- MLX vision readiness uses uvicorn startup logs and a serving probe, and
  excludes unsupported sampling flags. Endpoint runs no longer replace the
  model catalog's chat endpoint evidence.
- Cluster protocol and minimum rise from 10 to 11 because older provider
  loaders reject endpoint features and feature health checks. Upgrade every
  node together using the [protocol maintenance procedure](docs/protocol_versioning.md).

- Negative resolved launch `keep-alive` (for example `-1`) pins a run against
  zzRouter idle expiry and pressure reclaim. Set it through provider tiers or
  run-start parameters. Inference `keep_alive` hints still update idle timers,
  but never pin or unpin. Run reports expose `pinned: true`; a blocked launch
  keeps 409 `out_of_range` and names pinned holders with
  `reclaim_skipped_reason: pinned`. Explicit stop, Force replace and restart
  remain available; restart replays request overrides. Upgrade every worker before relying on pins:
  an older worker keeps `-1` as idle-only and may reclaim it under pressure.

- vLLM and llama.cpp size context to the GPU by default: new installs ship
  `max-model-len: auto` and `ctx-size: auto`, and the engine picks the largest
  context that fits (up to the model's own maximum). A number still sets it,
  per tier or per launch. Existing installs keep their configured value; set
  `auto` to opt in. Runs report the context the engine serves in
  `context_length`. With `gpu-memory-utilization: auto` as well, vLLM takes the
  free GPU memory; set a numeric context to share a GPU. Upgrade workers before
  using `auto`: an older worker drops it, and vLLM then starts at the model's
  maximum context.
- OpenTelemetry tracing and OTLP export are coordinator-only. Workers reject
  tracing or a collector endpoint during configuration load, save and startup;
  local Prometheus metrics remain supported. Switching a tracing/exporting
  coordinator to worker mode requires disabling tracing/export and restarting
  before the mode change.

## 0.2.2 (2026-10-14)

- Builds on Go 1.26.9 and golang.org/x/net v0.60.0, which fix reachable
  vulnerabilities in the standard library's net/http, crypto/tls,
  html/template, mime/multipart and os packages.
- The Windows release embeds provider templates and other bundled files with
  LF line endings, the same bytes as every other platform.
- Managed Python install errors use LF line endings on every platform.
- Optional OpenTelemetry tracing supports authenticated OTLP HTTP/protobuf and
  gRPC, parent-based sampling, safe HTTP metadata and connected dispatch/worker/MCP
  spans. Local metrics can remain enabled for trace-only collectors. Tracing stays
  disabled by default. See [configuration and activation](docs/observability.md).

## 0.2.1 (2026-10-14)

- Managed Linux update history reads the privileged updater's record through both the CLI and API.
- macOS process enumeration and PID lookup share bounded recovery for transient ENOMEM reads.
- Managed Python failures put pip's ERROR lines first and retain the captured command output.

## 0.2.0 (2026-10-14)

### Highlights

- ComfyUI custom-node Python dependencies can be selected by the human operator
  through `additional_packages` in the existing protected install policy. Force
  reinstall uses one hashed, wheel-only resolution; environment status reports
  drift. Node code and system dependencies remain operator-owned, and node
  `install.py` scripts are never executed by zzRouter.

- ComfyUI has a managed install on Linux/amd64 NVIDIA nodes through the existing
  provider install API, MCP and TUI. The shipped 0.40.0 source archive is SHA256
  pinned; dependencies use the hashed Python inventory. Upgrade replaces source
  and venv together, and uninstall keeps data and operator Python directories.
  See [installation and hand-install move-aside instructions](docs/comfyui.md#install-and-enable).

- ComfyUI model files can be listed, downloaded from Hugging Face, deleted and
  resolved from workflow metadata through the coordinator API, MCP `zz_api`,
  and `zzrouter providers models`. Files belong to the provider and stay outside
  the LLM catalog. See the [operator and agent recipe](docs/comfyui.md#model-files-through-the-coordinator).

- ComfyUI as a GPU tenant ([docs/comfyui.md](docs/comfyui.md)). zzRouter
  launches ComfyUI on a Linux NVIDIA node (`POST /zzrouter/v1/runs` with
  `provider: comfyui` and a `node`, no model) so its GPU memory joins the
  same admission, idle stop and eviction as LLM runs. `gpu-reserve-mib` is a
  reservation: an LLM launch that would need its unused part is refused, or
  evicts an idle ComfyUI run when eviction is on, and the reverse. While
  ComfyUI's queue is busy its run is neither idle nor evictable. Clients call
  ComfyUI directly at the run's `base_url`; zzRouter does not proxy it. The
  provider ships disabled and is enabled after a successful managed install.
- Ollama preloading supports embedding-only models through a capability-neutral empty-input request.

- MCP server for coding agents: `POST /zzrouter/v1/mcp` (coordinator, admin
  key) serves task-level `zz_*` tools for models, providers, runs, jobs and
  updates, plus a spec-searchable escape hatch. Setup in
  [docs/mcp.md](docs/mcp.md). Tool errors carry the RFC 9457 problem in
  `structuredContent`; tools that accept an `idempotency_key` honour it.
- Ollama models are runs. A model Ollama loads through zzRouter gets a real
  run id, a job, a log and a place in `/runs`, and is started, reused, stopped
  and restarted like a llama.cpp, vLLM or MLX run. `/api/ps` lists these runs.
  Models other clients load are adopted as runs (`started_by: external`); when
  Ollama unloads a model to fit another, the load that displaced it reports it
  in `evicted_runs`. A keep-alive is sent to Ollama only when one is set
  (`-1` pins as a number: the string `"-1"` was refused, so pinning through
  the API did not work before).
- Every run says what started it (`started_by`: `api`, `request` or
  `external`) and keeps its log on its node after it stops; a lookup of a
  stopped run's id says how to read it, and an evicted run's id names the run
  that evicted it.

### Behaviour changes

- Cluster protocol and minimum advance from 9/9 to 10/10 for source install
  recipes, which older strict provider schemas reject. Upgrade all nodes together
  using the maintenance procedure in [protocol versioning](docs/protocol_versioning.md).
  There is no rolling compatibility window.
- Shipped provider platforms and installation prerequisites now refresh with
  their recipes during reconciliation; enabled state and node tuning remain.
- Cluster protocol and minimum advance from 8/8 to 9/9 for provider model-store
  configuration and download targets. Upgrade all peers together during the
  maintenance window in [protocol versioning](docs/protocol_versioning.md);
  older peers refuse the new protocol. There is no rolling compatibility window.
- Managed update CLI apply and rollback submit through the API's handoff when
  run without root privileges. Root uses the same privileged executor with
  restart/health checks and refuses a busy updater. Submission permission errors
  explain the service-account and root options.
- Managed Linux updates include the operator client with the node and launcher.
  Rollback restores the matching client; legacy versions without one retain the
  working client and prune keeps its directory. New managed releases without a
  runnable matching client are refused. See [installation](docs/install.md) for
  adopting this behavior on an older service install.
- Providers can declare `run_scope: node`: one model-less run per node,
  started with `provider` and `node` and no `model_name`. Run reports carry
  `provider` and `base_url` (the node's reachable address); an `evicted_runs`
  entry always names its provider and omits `model` for model-less runs.
- The launcher applies a provider's `execution.working_dir`. The vLLM,
  llama.cpp and MLX templates carried an unused `working_dir: ./models` that
  would now break launches; it is removed, and reconcile removes it from
  installed configs.
- Cluster protocol and minimum advance from 7/7 to 8/8: older workers reject
  `run_scope`, `runtime.activity_probe` and the `reserve_mib` memory budget
  during strict provider loading. Upgrade all peers together using
  [protocol versioning](docs/protocol_versioning.md).
- Reservation allocator complements preserve exact fractional GiB, so rounding no longer gives an engine more memory than its accounted budget.
- Run launch, load and preview parameters accept JSON strings, numbers and booleans. Number literals are preserved when normalized to strings; null, objects and arrays are refused.

- Missing-job GET, cancellation and pre-stream failures return scoped
  `job_not_found` Problems at their owner. Proxied errors preserve retry metadata
  and use the public request identity. Job lists, snapshots and cancellation
  replies validate their expected success shape; transport failures use the
  shared sanitized routing error codes.
- Campaign cleanup distinguishes proven pre-dispatch download refusals from
  accepted or uncertain work. Captured acceptance markers retain conservative
  ownership checks; failed calls and confusion findings remain recorded.
- Deployments retain worker-job progress and terminal outcomes before any client
  read. Peer sync follows its own immutable job, and cancelling a deployment
  cannot stop a newer download using the same key. Per-node cancellation reports
  `cancelled`; tracking loss reports an unconfirmed worker outcome. Restart
  chains use retained placement outcomes after worker-job expiry.
- Cluster protocol and minimum advance from 6/6 to 7/7: asynchronous placement
  requires an observable job before work starts, with transfer evidence retained
  through terminal publication. Upgrade all peers together using the maintenance
  procedure in [protocol versioning](docs/protocol_versioning.md). This source
  change has no rolling compatibility window.

- Queued runs have readable logs before admission. Their log paths are fixed
  before publication, so concurrent log reads cannot race the launch.
- Launcher shutdown signals are captured before child creation. Signals and stdin
  closure share one bounded stop path, and exit removes only successfully
  published PID metadata while preserving prior metadata after a write failure.
- Readiness, lifecycle logs and audit events commit together, so a retired start
  cannot later announce itself as running. Stopping an adopted model also unloads
  it when Stop wins before readiness publication.
- Cold inference pinned to the local node binds its provider before selecting the
  native or translated API. Provider assignment by name or metadata hints happens
  during catalog publication, including models without a detected format.

- Inference retains a daemon load's failure when it finishes before startup
  handoff. Completed runs keep their actual outcome after the startup deadline.
- Warm local runs retain their provider and launched wire endpoints after catalog
  invalidation, so translated Messages and Responses stay on the correct API.
- MCP startup guidance names job collections and capability probes, limits
  idempotency keys to declared tool inputs, and distinguishes source metadata
  from serving details. Vision probes allow
  up to 256 tokens per image so reasoning models can reach a visible answer.
- Run and provider refusals use one wire table for status, retry delay and
  diagnostics. Cold-load responses retain memory-budget details and explicit
  run/job extensions; streaming and native dialects keep their existing shapes.

- Run idle expiry uses one registry reaper. Held requests survive their idle
  window; zero keep-alive ends after release and negative values pin against
  idle expiry. `keep-alive` and `evict-idle-on-memory-pressure` resolve through
  provider, model, node, node × model and request parameters. Runtime keep-alive
  and the node GPU eviction option supply compatibility defaults. Settings
  changes appear in affected-run reports and apply on restart.
- Cluster protocol and minimum advance from 5/5 to 6/6 for tier-resolved run
  settings. Older workers can ignore idle overrides or forward policy flags
  to engines. Upgrade every peer together using the maintenance procedure in
  [protocol versioning](docs/protocol_versioning.md).

- MCP `zz_models` returns compact model detail for one exact name or source-id
  match. Context metadata, template presence, defaults and source-reported
  capabilities stay separate from serving probes. Same-name physical sources
  now require an exact source identity; identical names on different Ollama
  backends remain separate catalog entries. Native show preserves its selected
  backend and upstream error status.
- MCP `zz_model_delete` deletes one exact physical model with node and source
  selectors. REST, Ollama and OpenAI deletion share the same guarded path:
  held weights and configured variant references return actionable 409 errors.
  Starts, queued admission and daemon adoption share physical deletion ownership.
  Retries replay completed deletions and failures that report applied effects.
- Cluster protocol and minimum advance from 3/3 through 4/4 to 5/5: internal
  model show retains source identity, and deletion requires exact worker selection
  and frozen physical run reservations. Upgrade every peer together using the maintenance
  procedure in [protocol versioning](docs/protocol_versioning.md).
- MCP `zz_job` can list recent jobs when `job_id` is omitted. Local and
  node-selected lists share deterministic paging; waits still require an id.
- MCP `zz_chat` replaces `tools: true` with `probe: tools` and adds `embed`
  and `vision` probes alongside default chat. Results carry request-local
  evidence and next steps; classified capability refusals preserve their errors.
  `zz_params_set` now explains how to create logical variants.

- Overload answers 503 with `Retry-After` (codes `capacity_exceeded` and
  `queue_wait_expired`), not 429. A request waits at most 30 seconds for a
  run's slot by default.
- Streams have a 10 minute first-byte and a 2 minute idle deadline; a stalled
  engine stream is cut and frees its slot. A stream that ends early ends with
  an error in the client's dialect, never a fabricated `[DONE]`; buffered
  answers are whole or a 502.
- A failed request is replayed to another replica only when the upstream
  never received it; a written failure answers 502 and still cools that
  replica down. An explicit `max_retries: 0` means no retry.
- Ollama: a second provider on the same daemon gets 409 for a model another
  provider's run holds; installing, upgrading or uninstalling Ollama is
  refused while it has runs, as for every engine. Run listings gain
  `expires_at` and `evicted_runs`.
- A launch that must wait for another one still claiming GPU memory is queued
  and reported as `launch_in_progress`. vLLM's automatic memory fraction is
  sized from what the model needs.
- A node refuses to start on a provider config that fails to load, and
  `start -d` waits until the node serves or fails.

### Fixes

- Rollback to a release containing the ownership-receipt reader repairs managed
  provider keys before strict loading and archives newer-only shipped providers.
  Supported operator edits remain. The compatibility floor is v0.2.0;
  v0.1.0 and other pre-reader builds require
  [manual configuration recovery](docs/install.md#manual-recovery-for-targets-before-v020).
- Provider preparation failures count as self-update boot attempts and refuse
  startup, including repair I/O failures whose remaining config still decodes.
- Provider sync checks fresh worker protocol evidence over mTLS before each
  round. An incompatible or unreadable peer receives no provider POST and stays
  missed in sync reports, even when cached as UP. Receiver validation still
  refuses incompatible bytes before disk writes if a worker changes after probing.
- GPU memory refusals explain why reclaim skipped a run (busy, in use or not idle),
  and unused commitments omit process IDs. Evicted-run lookups name a model-less
  evictor by its provider, using the same display name as the CLI.
- A request-tier `keep-alive` parameter no longer reaches a launched engine's
  command line; `keep_alive: 0` now ends a run when its last request finishes.
- A managed daemon whose start was refused at boot (the previous node's
  daemon still exiting) is retried until it starts.
- A finished download, a run start or stop and every catalog mutation publish
  the catalog before they answer; a model without its weights is never served.
- One resolver decides which node serves a model name; one table decides how
  every typed failure answers.
- A rollout that would split the cluster protocol is refused; a sleeping
  unselected peer no longer blocks one.

### Configuration, protocol and build

- Add optional `readiness_probe.stall_timeout` to detect silent engine starts.
  vLLM now allows 900s overall and fails after 240s without output; existing
  installs receive these values through managed provider reconciliation.
- Cluster protocol and minimum advance from 2 to 3: older workers reject
  `readiness_probe.stall_timeout` during strict provider configuration loading.
  Upgrade all peers together following
  [the protocol maintenance procedure](docs/protocol_versioning.md).

- Add opt-in node GPU memory reclamation through
  `gpu.evict_idle_on_memory_pressure` in `node.yaml` (default off). Launches that
  cannot fit stop eligible idle runs in activity order, wait briefly for memory
  release, and retry admission once. Keep-alive expiry shares the eligibility
  check and cannot claim a run with an active lease.

- Derive Messages and Responses translations for all providers declaring
  Chat Completions without the corresponding native API. Shipped provider
  configs now declare native endpoints only, and reconciliation carries that to
  existing installs. An explicit `*_compat` entry still loads and means the same
  thing. Catalogs and running snapshots report the same effective endpoints.
- Provider-declared engine failure classes now cover startup, process exit and
  inference. Memory exhaustion returns 409 `out_of_range`; input, template and
  tool-calling refusals return their specific 400 codes. Generic server errors
  keep their status. Existing installs receive the declarations through reconcile.
- Cluster protocol and minimum advance from 1 to 2: older provider schemas
  reject `runtime.failure_patterns`. Upgrade all peers together following
  [the protocol maintenance procedure](docs/protocol_versioning.md).

- Removed `model_defaults`, the release-managed per-model-family tier. No
  release shipped data in it after 0.1.0. Per-family settings belong in the
  operator's `models` tier, which accepts glob patterns. `/resolved` no longer
  reports a `model-default` tier. An install that still carries the block has
  it removed on start.
- Built with Go 1.26.8 (compiler, runtime and `net/http` bug fixes; no security
  fixes over 1.26.6).

## 0.1.0 (2026-10-08)

First public release.

- Peer sync uses the downloader's flat repository layout, preserving feature
  roles and reusing held files; forced sync fetches them again.

- Distributed model management through an authenticated API and terminal client.
- OpenAI, Anthropic Messages and Ollama compatible inference.
- Managed llama.cpp, vLLM and MLX runtimes, external Ollama and cloud providers.
- Virtual keys, teams, model access, quotas and usage accounting.
- Model features, provider parameter tiers and variants.
- No chat templates ship. When a model's own template refuses a request,
  llama.cpp errors come back as 400 `chat_template_rejected`, and
  `chat_templates` in `GET /zzrouter/v1` gives the API steps to install one.
- Cluster mTLS and signed updates from `stperic/zzrouter`.
- Every cluster node must run the same cluster protocol (`zzrouter-node version --json`).
- Built with Go 1.26.6; `govulncheck` reports no reachable vulnerabilities.
- Reproducible release builds: every platform of a tag carries the same version.

No private release history is included. Until 1.0, review compatibility notes
before upgrading.
