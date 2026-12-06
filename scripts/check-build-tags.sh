#!/usr/bin/env bash
# check-build-tags.sh verifies the optional-feature build tags.
#
# CI runs the default mode: a build plus targeted tests per tag. The
# full matrix is the release gate: run with --all for one combined build
# with all six tags plus the full test suite.
set -euo pipefail

export CGO_ENABLED=0 GOEXPERIMENT=greenteagc

# Build into a scratch file so tag checks never leave a `crush` binary in the
# working tree.
BUILD_OUT="$(mktemp)"
trap 'rm -f "$BUILD_OUT"' EXIT

ALL_TAGS="noq notelemetry noturtle nojs nogoogle nobedrock"

pkgs_for_tag() {
	case "$1" in
	noq | noturtle)
		echo "./internal/shell"
		;;
	notelemetry)
		echo "./internal/event"
		;;
	nojs)
		echo "./internal/codemode ./internal/agent/tools"
		;;
	nogoogle | nobedrock)
		echo "./internal/agent ./internal/message"
		;;
	*)
		echo ""
		;;
	esac
}

# existing_pkgs filters a package list down to packages that exist.
existing_pkgs() {
	local pkgs=""
	local pkg
	for pkg in $1; do
		if [ -d "${pkg#./}" ]; then
			pkgs="$pkgs $pkg"
		else
			echo "skipping missing package: $pkg" >&2
		fi
	done
	echo "$pkgs"
}

mode="${1:-}"

if [ "$mode" = "--all" ]; then
	echo "== go build -tags '$ALL_TAGS' ."
	go build -tags "$ALL_TAGS" -o "$BUILD_OUT" .
	echo "== go test -tags '$ALL_TAGS' ./..."
	go test -tags "$ALL_TAGS" ./...
	exit 0
fi

if [ "$mode" = "--vet-only" ]; then
	for tag in $ALL_TAGS; do
		pkgs="$(existing_pkgs "$(pkgs_for_tag "$tag")")"
		echo "== go vet -tags $tag $pkgs"
		# shellcheck disable=SC2086 # $pkgs is an intentional word list.
		go vet -tags "$tag" $pkgs
	done
	echo "== go vet -tags '$ALL_TAGS' ./..."
	go vet -tags "$ALL_TAGS" ./...
	exit 0
fi

if [ -n "$mode" ]; then
	echo "usage: $0 [--vet-only|--all]" >&2
	exit 2
fi

for tag in $ALL_TAGS; do
	pkgs="$(existing_pkgs "$(pkgs_for_tag "$tag")")"
	echo "== go build -tags $tag ."
	go build -tags "$tag" -o "$BUILD_OUT" .
	echo "== go test -tags $tag $pkgs"
	# shellcheck disable=SC2086 # $pkgs is an intentional word list.
	go test -tags "$tag" $pkgs
done

echo "all build-tag checks passed"
