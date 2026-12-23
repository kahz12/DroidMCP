#!/bin/bash
# Reproducible android/arm64 build for all DroidMCP MCP servers. GOOS=android,
# not linux: Android's seccomp filter kills an app that calls faccessat2, which
# a linux build's os/exec.LookPath does. Flags match
# .github/workflows/build.yml and the Makefile so local, CI and release
# binaries are byte-identical when produced from the same commit with the
# same Go release:
#
#   -trimpath           : remove $GOPATH / build host paths from the binary
#   -ldflags '-s -w'    : strip symbol table + DWARF
#   -ldflags '-buildid=': leave the Go build ID empty (it hashes build settings)
#   -ldflags '-X ...Version=<v>': stamp the build version (from the git tag)
#
# A SHA256SUMS file is generated alongside the binaries so operators can
# verify what they install.
set -euo pipefail

mkdir -p bin

# Same version derivation as the Makefile; override with VERSION=... if needed.
VERSION="${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}"

SERVICES=("filesystem" "github" "scraper" "termux" "network" "clipboard" "media" "sqlite" "sensors" "notifications" "contacts" "sms" "llmproxy" "automation" "calendar")

for service in "${SERVICES[@]}"; do
    echo "Building $service for ARM64 (version $VERSION)..."
    CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
        go build \
            -trimpath \
            -ldflags="-s -w -buildid= -X github.com/kahz12/droidmcp/internal/buildinfo.Version=${VERSION}" \
            -o "bin/droidmcp-$service" \
            "./cmd/$service"
done

( cd bin && sha256sum droidmcp-* > SHA256SUMS )
echo "Wrote bin/SHA256SUMS"

echo "Done."
