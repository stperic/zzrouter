#!/usr/bin/env bash
# Run from the repo root after downloading the pinned Go modules.
set -euo pipefail

output="${1:?notice output file required}"
platforms="${2:?comma-separated goos/goarch pairs required}"
CGO_ENABLED=0 go run github.com/stperic/common/cmd/zzrelease notices \
    --output "$output" --tags release --platforms "$platforms" ./cmd/...

# The Go collector covers module roots. These imported packages also carry
# their own license in a subdirectory. Resolve paths through the module graph.
append_license() {
    local module="$1" file="$2" dir
    dir="$(go list -m -f '{{.Dir}}' "$module")"
    if [ -z "$dir" ] || [ ! -s "$dir/$file" ]; then
        echo "Missing license for $module/$file" >&2
        exit 1
    fi
    printf '\n\n%s/%s\n\n' "$module" "$file" >> "$output"
    cat "$dir/$file" >> "$output"
}
append_license github.com/go-openapi/runtime middleware/denco/LICENSE
append_license github.com/prometheus/client_golang internal/github.com/golang/gddo/LICENSE
append_license github.com/stretchr/testify internal/difflib/LICENSE
append_license github.com/stretchr/testify internal/spew/LICENSE

console=internal/server/web/console/vendor/THIRD_PARTY_NOTICES.txt
test -s "$console"
printf '\n\nEmbedded web console\n\n' >> "$output"
cat "$console" >> "$output"
