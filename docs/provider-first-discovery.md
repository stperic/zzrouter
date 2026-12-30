# Provider-first model discovery

## Operator workflow

In the Console or TUI, open Models, then Discover, and choose an inference provider. The TUI highlights your previous choice and waits for Enter before loading its catalog. For a local engine, select a compatible model, review its weights and pick an eligible node. For a hosted provider, select a catalog model or enter the exact ID accepted for inference. The coordinator registers hosted models and makes them available for routing.

In the TUI, press Esc in a catalog to return to the provider chooser. Press Esc
again to leave Discover. Catalogs backed by Hugging Face share one table layout.
Long repository names are shortened to leave room for the metadata columns.

vLLM browses Hugging Face Safetensors repositories, ordered by downloads by
default. Discovery checks `config.json` against the pinned vLLM architecture
registry and verifies the weight files. llama.cpp browses GGUF repositories
and checks the architecture and quantization in each candidate file against its
pinned build. Both clients show Hugging Face as the source and report the count
for the current page. Both clients show reported Hub trends, downloads, likes and
dates alongside runtime and format. [vLLM model support](https://docs.vllm.ai/en/v0.29.0/models/supported_models/#hugging-face-hub) ·
[llama.cpp model loading](https://github.com/ggml-org/llama.cpp/blob/b10549/README.md#quick-start)

Both clients request and display one verified page at a time. The Console
requests 30 results and the TUI uses the terminal height for its page limit.
Changing the catalog sort keeps the current rows visible until the first page
in the new ranking is ready. Next and Page Down follow the cursor for the
active sort. A sparse or slow catalog can leave a shorter page with a continuation.
The Name sort applies to the current page.
The coordinator gathers ranked Hub batches, checks candidates in parallel and
returns the results and continuation in one response. If verification fails
after some usable results, the page includes a warning. The continuation can
also be present on a short or empty page.
If Hugging Face rate limits a search, both clients keep the visible results
and show when to retry. The coordinator serves cached pages during the cooldown.
Different searches share in-progress checks for the same public, ungated
revision and engine. Completed compatibility decisions are reused across sorts.
Missing files and interrupted checks remain retryable.
Save an access token in the coordinator's Hugging Face connection to use it
for searches, model cards, and weight inspection. Public repositories can be
searched without a token. For gated models, the token's account needs access
to the repository.

Strata 0.1.44.1 starts with the Qwen3.8-Flash-Next family recommended by that
release. A name, author or tag filter searches the GGUF catalog using the same
release checks. [Strata release guide](https://github.com/Niko1221/Strata/blob/v0.1.44.1/README.md)

In the Console, browser Back and Forward restore your provider, filters and results page in the same signed-in tab. In the TUI, **Guided Setup → Deploy your first model** opens discovery and returns to the checklist when you leave. The checklist advances after the coordinator accepts a deployment or registration.

The compatibility check covers the model architecture, weight layout and quantization supported by a specific engine release. Capacity, installation state and feature availability on a node are separate deployment checks. Omit candidates with missing or unsupported compatibility evidence. Preserve the ability to explicitly browse the raw registry through the existing API.

## Direct Hugging Face imports

When you already have a model page, choose vLLM, llama.cpp, MLX or Strata
in discovery, then **Import from Hugging Face** in the Console or **Advanced
import** (Ctrl+A) in the TUI. Paste its HTTPS model URL or `owner/repo`. Review the
identified weights, select a file for GGUF and choose where to download it.
This also works when the installed provider release has no verified catalog.
The preview checks weight format and layout. For a vLLM or MLX directory,
it looks for the model config, tokenizer, complete Safetensors weights and
the Hub's tensor inventory. Whether that runtime can serve the model on your
hardware remains unverified.

For the API, preview the repository with the existing variants endpoint.

```sh
curl -G "$COORDINATOR/zzrouter/v1/registries/huggingface/variants" \
  -H "X-API-Key: $ZZROUTER_ADMIN_API_KEY" \
  --data-urlencode 'engine=vllm' --data-urlencode 'manual=true' \
  --data-urlencode 'id=https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GPTQ-Int4'
```

Read `data.model_id` and `data.manual_selection`. The model ID uses the publisher’s spelling even when the link uses different capitalization. Use the returned ID for download and keep the selected filename exactly as shown. Send this JSON to
`POST /zzrouter/v1/deployments`, replacing the revision with the returned
40-character commit and the node with the name of your worker.

```json
{
  "manual": true,
  "registry": "huggingface",
  "model": "Qwen/Qwen2.5-0.5B-Instruct-GPTQ-Int4",
  "provider": "vllm",
  "format": "safetensors",
  "discovery_revision": "<revision from the preview>",
  "nodes": ["gpu-worker"]
}
```

For GGUF, include the exact `file` selected from the preview. A model page
shows up to 16 choices. To select any other variant directly, paste its
Hugging Face file link, such as `https://huggingface.co/owner/repo/blob/main/quant/model-Q6_K.gguf`.
For split weights, use the first shard's link to download the complete set. If the
repository changes, the coordinator returns HTTP 409. Inspect it again
before submitting a new download.

## Implementation plan

1. **Establish compatibility for a concrete download.** Extend the Hugging Face client in `pkg/modelregistry/search`. Check published release support against the immutable revision returned by the Hub. For vLLM, use the native architecture registry and supported weight configurations. For llama.cpp, require a supported GGUF architecture, a supported weights variant and complete shards. Exclude companion files and adapters. For MLX, distinguish MLX-LM from MLX-VLM and inspect the checkpoint configuration and weights. Derive support from upstream release data and document how to refresh it. Use bounded, cancellable metadata reads through the configured registry connection.
2. **Expose inference providers in discovery.** Extend `ModelSearchService`, its card handler, and the registry variants handler. Keep the catalog identity (Hugging Face repository ID) and carry the selected engine, runtime version, model format, revision and eligible GGUF file paths in typed compatibility metadata. Key caches by the engine profile and connection. A page containing only filtered rows can still have an upstream continuation. Preserve that cursor and distinguish an exhausted catalog from an upstream error.
3. **Retain and recheck the selection.** Route the Console, TUI, CLI and MCP through the same server contract. Keep deep links, paging and details scoped to the selected engine. Offer the exact eligible GGUF files or the verified whole-repository checkpoint. Scoped deployments must carry the expected revision, actual registry, engine, format, and chosen file when applicable. Recheck compatibility and target runtime before scheduling downloads. Carry the immutable revision through the existing worker download contract.
4. **Verify the flow.** Exercise compatible and incompatible models, incomplete shards, adapters, missing configuration, mismatched releases, provider switches, pagination, deep links, whole-repository downloads, stale revisions and targeted placement. Exercise Ollama, cloud catalogs, and the explicit raw-registry API. Update the discovery and deployment OpenAPI contracts, agent tool instructions, Console guide and changelog.

## Catalog coverage

| Provider | What makes a repository selectable |
| --- | --- |
| vLLM 0.29.0 | A native vLLM architecture, tokenizer, and complete unquantized BF16, FP16, or FP32 Safetensors. The versioned vLLM registry establishes architecture support. Hugging Face supplies the searchable checkpoint IDs, weights, and revisions. Hardware-specific quantizations are outside this catalog. |
| llama.cpp b10549 | An available GGUF variant with a supported architecture and file type in its header. Each split set must have all its files. |
| MLX-LM 0.31.3 and MLX-VLM 0.7.6 | A published MLX checkpoint with a recognized loader, complete weights, and matching tensor and quantization metadata. Uniform affine quantizations and dense weights are supported. Vision checkpoints also need a processor configuration file and a matching MLX-VLM release. |
| Strata 0.1.44.1 | A complete GGUF for the configured `qwen4exp` architecture and a file type evidenced by this Strata release. |
| Local Ollama | Browse the Ollama library, pick a local version tag and choose a healthy node running Ollama. Hosted versions are available through Ollama Cloud. |
| Anthropic, Cloudflare, Gemini, Groq, Ollama Cloud, OpenAI and OpenRouter | Search the connected provider's catalog or enter a known ID. Registration preserves case, namespaces and version suffixes. |
| Azure OpenAI and Amazon Bedrock | The shipped connections use manual registration. Enter the deployment name for Azure or the model ID or inference profile accepted by Bedrock. An operator-configured catalog can also supply a list. |

Selecting a vLLM checkpoint checks native architecture support, tokenizer and weight layout, and tensor types. The card links to the exact revision of `config.json` and to `generation_config.json` when the publisher includes it. In the Console, choose an installed model under Available, then Parameters, to configure serving options such as `max-model-len`, `gpu-memory-utilization`, and `tensor-parallel-size`. Serving options take effect when the runtime starts. [vLLM 0.29.0 engine arguments](https://docs.vllm.ai/en/v0.29.0/configuration/engine_args/)

The coordinator can return up to 250 verified repositories per request. It checks
a small initial batch followed by larger batches sized to the remaining rows,
and keeps the Hub continuation if the bounded scan stops early. One verified
GGUF is enough to show a search result. A GGUF batch fits in one wave of
parallel checks so the coordinator can advance its continuation after each wave.
Probes stop early for unsupported architectures. For supported models, each
probe reads the metadata table within a 16 MiB cap so split declarations after
the tokenizer are checked. Opening a result checks up to 16 variants.

The support tables are checked into the repository. When an engine pin changes, run `go generate ./pkg/modelregistry/search`, review the upstream changes and run `go test ./pkg/modelregistry/search`. An unrecognized release requires a refreshed compatibility profile before it can return verified results.

## API decisions

| Operation | Contract |
| --- | --- |
| List providers | `GET /zzrouter/v1/search?type=providers` returns the verified `weight_format` for supported engine releases. Cloud providers report `connection_ready` for direct registration and `discovery_available` for browsing. |
| Search | `GET /zzrouter/v1/search?type=models&provider=llamacpp&q=Qwen` returns a page for the engine. A result keeps `discovery.provider=huggingface` and adds `discovery.compatibility`. Clients can send `name_pattern` to match ordered substrings separated by `*` before the coordinator fills the page. |
| Inspect | `GET /zzrouter/v1/models/card/{engine}/{org}/{repo}?revision={sha}` rechecks the selected revision. Scoped GGUF details use `GET /zzrouter/v1/registries/huggingface/variants?id={org}/{repo}&engine=llamacpp&revision={sha}`. |
| Download | `POST /zzrouter/v1/deployments` with `registry`, `provider`, `model`, `format`, `discovery_revision` and the exact `file` for GGUF. A whole-repository checkpoint omits `file`. |
| Register a cloud model | `POST /zzrouter/v1/deployments` with the exact `model` and both `registry` and `provider` set to the cloud key. For example, use `openrouter/auto` as the model and `openrouter` as the provider and registry. |

## Acceptance and validation

- Searching by provider shows only downloads with positive evidence for its supported release. Unknown model architectures, unsupported quantizations and incomplete weights cannot become choices through a name, tag or publisher match.
- The selected provider survives search, paging, detail navigation and deployment. Changing provider discards the previous result and variant. A deployment using a stale revision, a different format or an unlisted file fails before any download job starts.
- Run focused Go race tests for discovery, clients, placement and MCP, the Console lifecycle tests, and the repository build, vet, lint and regression checks. Exercise public Hub metadata with small representative repositories and record the extent of installation verification.

The browser and TUI acceptance tests exercise all 14 shipped provider choices with isolated coordinator responses. The Go registration test posts and reads back an exact model ID for each of the nine cloud providers on a temporary coordinator. A connected provider with routing disabled can save registrations. They appear under Available when routing is enabled.

Anonymous catalog checks exercised vLLM, llama.cpp, Strata, MLX text and vision, the native Ollama library, Ollama Cloud and OpenRouter. The native Ollama check found the local `qwen2.5:0.5b` tag. The cloud checks preserved `gpt-oss:120b` and `openrouter/auto`. The llama.cpp check downloaded the 1,750,560-byte `aladar/llama-2-tiny-random-GGUF` test file and verified its published SHA-256. An advanced import of `Qwen/Qwen2.5-0.5B-Instruct-GPTQ-Int4` completed through MCP. The downloaded checkpoint generated a response with vLLM 0.29.0 on an RTX PRO 6000 using the provider’s managed CUDA toolkit.

## Installation behavior

Available lists imported GGUF weights by repository and exact entry file, for example `publisher/weights#Q4/model.gguf`. Use the returned name for a run or route. The reference stays the same when another quantization is installed. An older short name and its settings continue to work while that name identifies a single file on the node. Upgrade the coordinator and all workers to cluster protocol 28 together.

For GGUF, node placement uses the selected file's own architecture. A repository can publish weights for several architectures. For a whole MLX or vLLM checkpoint, discovery and node placement use the model family declared in `config.json`. Discovery checks that every weight index in the download references a complete set of shards, including secondary indexes in subdirectories. The worker also needs support for installing a verified directory. It checks for conflicting files left by another installation and reports them before replacing any weights. Move the conflicting installation aside or pick a clean node and retry. Older workers that lack this check need an upgrade for whole-checkpoint downloads.

Once a whole checkpoint is complete, the worker records its format and revision in the local integrity manifest. This lets a catalog refresh recognize an MLX conversion even when the repository and weights have ordinary names. Each target also checks its installed engine release before the deployment begins.

## Source material

vLLM documents supported architectures and example checkpoints by release. The engine registry describes what the pinned implementation can resolve. [Supported models](https://docs.vllm.ai/en/v0.29.0/models/supported_models/) · [vLLM registry](https://github.com/vllm-project/vllm/blob/v0.29.0/vllm/model_executor/models/registry.py)

llama.cpp documents Hugging Face as a source of GGUF downloads and defines GGUF architecture identities in its engine. [Model guide](https://github.com/ggml-org/llama.cpp/blob/master/docs/models.md) · [llama.cpp architectures](https://github.com/ggml-org/llama.cpp/blob/b10549/src/llama-arch.cpp)

MLX-LM and MLX-VLM maintain separate loaders for text and multimodal models. The Hub publishes repository revisions, file inventories and model configuration. [MLX-LM](https://github.com/ml-explore/mlx-lm) · [MLX-VLM](https://github.com/Neywa-Labs/mlx-vlm) · [Hugging Face Hub API](https://huggingface.co/docs/huggingface_hub/en/package_reference/hf_api)
