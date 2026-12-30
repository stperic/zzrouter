# Contributing to zzRouter

Bug reports, documentation improvements, and focused pull requests are welcome.
For security issues, follow the [private reporting process](SECURITY.md). Remove
credentials, request bodies, and private host details from logs and examples.

## Public checks

The Go binaries currently depend on a [private module](docs/shared-installation.md).
You can work on documentation and run the console unit tests without Go module
access. Use Git, Python 3.9 or later, and Node.js 24 or later from the repository root.

```sh
python3 scripts/check-public.py
node --test internal/server/web/console/tests/*.test.mjs
```

For changes to bundled web dependencies, use the checked-in lockfile.

```sh
cd scripts/console-vendor
npm ci
npm run check
npm run build
```

Review changes to generated assets and notices together. The browser suite
also requires Chrome. Set `CONSOLE_CHROME` to its executable and run
`npm run test:browser` in the same directory.

## Go builds and tests

Use the Go version in [go.mod](go.mod) and golangci-lint v2.11.4. Windows
resources also require go-winres (`make deps-dev`). Configure
[authorized module access](docs/shared-installation.md#private-module-access)
before running the following from the repository root.

```sh
export GOPRIVATE=github.com/stperic/common
go mod download
make build
go vet ./...
go test -race -timeout 25m ./...
make lint
```

The default suite uses temporary fixtures and local listeners. It needs no
model downloads, cloud credentials, or existing cluster. Format changed Go
files with `gofmt` and add tests for changed behavior.

## Pull requests

Explain the problem, the change, and which checks you ran. If you lack module
access, say so. Forks cannot receive the project's private dependency key.
Maintainers review the patch before running the Go checks in a trusted context.
Never include credentials or copies of private modules in a pull request.

Contributions are licensed under the project's [Apache 2.0 license](LICENSE).
