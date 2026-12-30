<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="internal/server/web/console/brand/wordmark-dark.svg">
    <img src="internal/server/web/console/brand/wordmark-color.svg" width="320" alt="zzRouter">
  </picture>
</h1>

zzRouter lets applications and AI agents run models across Linux, macOS, and Windows
through one API. Start with one computer and add workers when you need more capacity.
The coordinator routes requests to local engines such as llama.cpp, vLLM, MLX, and
Ollama, or to cloud providers.

Use OpenAI, Anthropic Messages, or Ollama clients. Give each application its own
key and use teams to control access, quotas, and spending. Agents can manage model
downloads and launches through [MCP](docs/mcp.md). Operators retain control of
drivers, system packages, and which managed runtimes can run.

## Install a published release

[Download zzRouter](https://github.com/stperic/zzrouter/releases/latest) for
Linux or macOS (amd64 and arm64) or Windows (amd64). The prebuilt binaries
run without a Go installation.

**Choose the instructions that match your download.** The published
[v0.2.3 release](https://github.com/stperic/zzrouter/releases/tag/v0.2.3)
contains three platform-suffixed binaries. The bundled installer, browser console,
and owner setup described on `main` are newer. Check the
[changelog](CHANGELOG.md) before using features from the development branch.

- [Linux and macOS download, verification, and startup](docs/install.md#linux-and-macos-download)
- [Windows download, verification, and startup](docs/install.md#windows)
- [Upgrades and rollback](docs/install.md#updates-and-rollback)

## Try a local node

For v0.2.3, install all three binaries on a computer with **no running node
or existing zzRouter configuration**. Initialization can stop a running node.
Run the following as a regular user in a new, empty directory.

```sh
zzrouter-node config init
```

Open the generated `node.yaml` in the [configuration directory](docs/configuration.md).
Set `node.bind` to `127.0.0.1` before starting. The template listens on all
interfaces by default. Leave authentication enabled and keep generated keys private.

```sh
zzrouter-node start --no-setup
```

In a second terminal on the same computer, check the node and list the available
providers and models. On Unix, repeat `export PATH="$HOME/.local/bin:$PATH"`
in the second shell. In Windows PowerShell, use `curl.exe` in place of `curl`
and make sure the extracted folder is on your PATH.

```sh
curl -fsS http://127.0.0.1:9090/health
zzrouter providers
zzrouter list
```

An empty model list is normal on a new node. Use `zzrouter --help` and the
[agent quickstart for v0.2.3](https://github.com/stperic/zzrouter/blob/v0.2.3/docs/agent_quickstart.md)
to choose a provider, download compatible weights, and start a model.

## Build from source

All Go dependencies are public. On macOS or Linux, use Git, Go 1.26.12 or
later, GNU Make, and `shasum` to build the client, launcher, and node.
For Windows, see the [source build instructions](docs/shared-installation.md).

```sh
git clone https://github.com/stperic/zzrouter.git
cd zzrouter
go mod download
make build
./zzrouter --help
```

To run a node, follow the [source installation steps](docs/shared-installation.md#install-a-local-build)
and [create an owner account](docs/install.md#first-connection). The
[browser console](docs/web-console.md) can connect a provider, prepare a model,
and issue application keys. See [Contributing](CONTRIBUTING.md) for tests and lint.

## Documentation

The links below describe `main`. For a tagged build, use the documentation
under its GitHub tag.

- [Configure a node and providers](docs/configuration.md)
- [Discover and download compatible models](docs/provider-first-discovery.md)
- [Management and inference APIs](docs/api.md) and [model features](docs/model_features.md)
- [Provider operations and native connections](docs/provider-extensibility.md)
- [Managed Python recipes](docs/typed_provider_recipes.md)
- [Cluster networking](docs/cluster_networking.md) and [protocol compatibility](docs/protocol_versioning.md)
- [Backup and recovery](docs/recovery.md)
- [Security model](docs/security.md) and [private vulnerability reporting](SECURITY.md)

## License

zzRouter is licensed under the [Apache License, Version 2.0](LICENSE).
See [NOTICE](NOTICE) for attribution. Release archives include
`THIRD_PARTY_NOTICES`. Third-party software and downloaded models have their own terms.
