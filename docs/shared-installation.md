# Building with the shared module

zzRouter imports `github.com/stperic/common` for installation, updates,
file operations, HTTP clients, and MCP. [go.mod](../go.mod) pins the required
version. The dependency is privately hosted. All three binaries require access
to compile. [Published archives](https://github.com/stperic/zzrouter/releases)
are available without source access.

## Private module access

With an authorized GitHub account, configure Git authentication for GitHub
using your preferred credential helper. If you use the GitHub CLI, run
`gh auth setup-git`. Add the module path to `GOPRIVATE` so Go fetches it
directly, keeping the request off public module proxies and checksum services.

```sh
export GOPRIVATE=github.com/stperic/common
go mod download
make build
```

A private module error can mean the account lacks read access. There is no
public mirror or required sibling checkout. See [Contributing](../CONTRIBUTING.md)
for checks that can run without this dependency.

## Release responsibilities

The shared module handles archive extraction, checksums, signing, and common
installation primitives. zzRouter defines the publisher identity, platform
and binary names, service accounts, launcher digest, and activation checks.
The [release workflow](../.github/workflows/release.yaml) builds the binaries,
generates notices and software inventories, and signs the checksum file.

The [installation guide](install.md) describes how to verify downloads and
upgrade existing installations. The [MCP guide](mcp.md) documents the public
agent interface.
