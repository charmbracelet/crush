#!/usr/bin/env bash
# Build an opt-in, UPX-compressed "tiny" Crush binary.
#
# Caveats:
# - Startup decompression cost: UPX-compressed binaries must decompress
#   themselves in memory at launch, which adds startup latency and memory
#   overhead on every invocation compared to an uncompressed binary.
# - AV/Gatekeeper false positives: Antivirus engines and macOS Gatekeeper
#   frequently flag or block UPX-packed executables as suspicious because
#   packing is also used by malware; expect false-positive detections.
# - `go version -m` may not read compressed buildinfo: the standard Go
#   tooling inspects binaries by reading their build-info section, which
#   is compressed inside a UPX-packed binary and may be unreadable.
# - Many packagers ban UPX: some Linux distributions and package
#   maintainers prohibit UPX-packed binaries in packages, so this artifact
#   is not suitable for distro packaging.
# - Unsigned beyond the published SHA256: this build is not code-signed
#   (no notarization/signing); the printed SHA256 is the only integrity
#   reference, so verify the digest before trusting the binary.

set -euo pipefail

if ! command -v upx >/dev/null 2>&1; then
	echo "error: 'upx' not found on PATH" >&2
	echo "Install it with one of:" >&2
	echo "  apt install upx-ucl  # Debian/Ubuntu" >&2
	echo "  brew install upx     # macOS/Homebrew" >&2
	echo "  pkg install upx      # Termux" >&2
	exit 1
fi

# Build from the repository root regardless of the caller's cwd.
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

export CGO_ENABLED=0 GOEXPERIMENT=greenteagc

goos="${GOOS:-$(go env GOOS)}"
goarch="${GOARCH:-$(go env GOARCH)}"
export GOOS="$goos" GOARCH="$goarch"

out="crush-tiny_${GOOS:-$(go env GOOS)}_${GOARCH:-$(go env GOARCH)}"
if [[ "$goos" == "windows" ]]; then
	out="${out}.exe"
fi

# Optional TINY_TAGS (e.g. nobedrock,nogoogle,nojs,noturtle,notelemetry,noq)
# is passed as -tags when set.
go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" ${TINY_TAGS:+-tags "$TINY_TAGS"} -o "$out" .

upx --best --lzma "$out"

ls -l "$out"
sha256sum "$out"
