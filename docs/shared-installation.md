# Building with the shared module

zzRouter uses [common](https://github.com/stperic/common) for installation,
updates, file operations, HTTP clients, and MCP. The Go toolchain downloads
the version pinned in [go.mod](../go.mod) and checks it against [go.sum](../go.sum).
A public checkout includes everything you need to start the build.

## Build prerequisites

Use Git, Go 1.26.12 or later, GNU Make, a POSIX shell, and `shasum`. On Windows
amd64, run the build in a shell such as Git Bash with these tools on your PATH.
Run `make deps-dev` first on Windows for the go-winres resource compiler.
If `GOBIN` is unset, Go installs tools in the `bin` directory under `go env GOPATH`.
Add that directory to your PATH.

From the repository root, run

```sh
go mod download
go mod verify
make build
```

This builds `zzrouter`, `zzrouter-launcher`, and `zzrouter-node` in the
checkout root, with the `.exe` suffix on Windows. The node embeds the digest
of its matching launcher. Keep the three binaries together. For tests and
lint, see [Contributing](../CONTRIBUTING.md).

## Install a local build

For a new coordinator, run the command for your platform from the checkout
root. The installer starts a node. Review the [service options](install.md#supervised-services)
before installing on a machine that already runs zzRouter.

| Platform | Command |
| --- | --- |
| macOS or Linux | `bash scripts/install.sh --from-source` |
| Windows PowerShell | `.\scripts\install.ps1 -FromSource` |

Continue with the [first connection](install.md#first-connection).

### Build a worker from source

Build the same Git revision on the worker as on the coordinator. In the
coordinator console, open **Nodes > Add compute node** and choose the worker's
operating system and installation type. Run the displayed **Install as a worker**
command from the checkout root with one change.

| Platform | Replace | With |
| --- | --- | --- |
| macOS or Linux | `./install.sh` | `scripts/install.sh --from-source` |
| Windows PowerShell | `.\install.ps1` | `.\scripts\install.ps1 -FromSource` |

Keep the worker role, cluster port, and service options from the displayed
command. Continue with **Connect to this router** in the
[pairing instructions](install.md#add-another-computer).

## Release responsibilities

The shared module handles archive extraction, checksums, signing, and common
installation primitives. zzRouter defines the publisher identity, platform
and binary names, service accounts, launcher digest, and activation checks.
The [release workflow](../.github/workflows/release.yaml) builds the binaries,
generates notices and software inventories, and signs the checksum file.

The [installation guide](install.md) describes how to verify downloads and
upgrade existing installations. The [MCP guide](mcp.md) documents the public
agent interface.
