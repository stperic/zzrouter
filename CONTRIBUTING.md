# Contributing to zzRouter

Bug reports, documentation improvements, and focused pull requests are welcome.
For security issues, follow the [private reporting process](SECURITY.md). Remove
credentials, request bodies, and private host details from logs and examples.

## Documentation and console checks

Use Git, Python 3.9 or later, and Node.js 24 or later from the repository root.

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

Install the [build prerequisites](docs/shared-installation.md) and a C compiler
for the race detector. Run `make deps-dev` to install golangci-lint v2.11.4
and go-winres. Put the Go tools directory on your PATH, then run these checks
from the repository root.

```sh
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

Explain the problem, the change, and which checks you ran. The Go builds,
race tests, lint, and vulnerability checks also run on pull requests from forks.

Contributions are licensed under the project's [Apache 2.0 license](LICENSE).
