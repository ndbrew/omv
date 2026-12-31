#!/bin/sh
# Build the omv CLI into dist/omv, for this machine's platform. Needs Go and gcc.
set -eu
cd "$(dirname "$0")/.."

# Not a release version, so the build uses the latest images, but says which commit it came from.
version=dev-$(git describe --always --dirty)
go build -ldflags "-X github.com/ndbrew/omv/internal/cli.Version=$version" -o dist/omv ./cmd/omv
./dist/omv version
