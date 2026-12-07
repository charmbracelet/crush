#!/usr/bin/env bash
# check-build-tags.sh verifies the optional-feature build tags.
#
# CI runs the default mode: a build plus targeted tests per tag, the
# four-combo `liteprovider` matrix, and the lite dependency assertions.
# The full matrix is the release gate: run with --all for one combined
# build with every tag (including `liteprovider`, so the combination is
# pure lite mode) plus the full test suite.
set -euo pipefail

export CGO_ENABLED=0 GOEXPERIMENT=greenteagc

# Build into a scratch file so tag checks never leave a `crush` binary in the
# working tree.
BUILD_OUT="$(mktemp)"
trap 'rm -f "$BUILD_OUT"' EXIT

ALL_TAGS="liteprovider noq notelemetry noturtle nojs nogoogle nobedrock"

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
	liteprovider)
		echo "./internal/agent ./internal/agent/parity ./internal/message ./internal/agent/hyper ./internal/agent/liteprovider/..."
		;;
	*)
		echo ""
		;;
	esac
}

# existing_pkgs filters a package list down to packages that exist. A trailing
# `/...` pattern is checked against its base directory.
existing_pkgs() {
	local pkgs=""
	local pkg dir
	for pkg in $1; do
		dir="${pkg#./}"
		dir="${dir%/...}"
		if [ -d "$dir" ]; then
			pkgs="$pkgs $pkg"
		else
			echo "skipping missing package: $pkg" >&2
		fi
	done
	echo "$pkgs"
}

# check_lite_deps asserts the lite provider stack really drops the generated
# SDK providers instead of merely not calling them. Always use the `./...`
# pattern: a bare `go list -deps` only walks the main package.
check_lite_deps() {
	local deps

	echo "== go list -deps -tags liteprovider ./..."
	deps="$(go list -deps -tags liteprovider ./...)"
	if echo "$deps" | grep -E 'charmbracelet/openai-go|charm.land/fantasy/providers/(openai|openaicompat|openrouter|vercel|azure|google)|google.golang.org/genai'; then
		echo "liteprovider still links the OpenAI/Google SDK stack" >&2
		exit 1
	fi

	echo "== go list -deps -tags liteprovider,nobedrock ./..."
	deps="$(go list -deps -tags liteprovider,nobedrock ./...)"
	if echo "$deps" | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|google.golang.org/genai'; then
		echo "liteprovider,nobedrock still links the Anthropic/Google SDK stack" >&2
		exit 1
	fi

	echo "== go list -deps -tags liteprovider,nobedrock,nogoogle ./..."
	deps="$(go list -deps -tags liteprovider,nobedrock,nogoogle ./...)"
	if echo "$deps" | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|charmbracelet/openai-go'; then
		echo "pure lite mode still links the Anthropic/Google/OpenAI SDK stack" >&2
		exit 1
	fi
}

# check_lite builds every lite combination, tests the lite packages, and
# asserts the dependency graph. The SDK Anthropic provider stays linked only
# for the SDK Bedrock path in plain `liteprovider`; the `nobedrock` combos drop
# it, and the pure combo drops the Anthropic/Google/OpenAI SDK stack entirely.
check_lite() {
	local combo pkgs

	for combo in \
		liteprovider \
		liteprovider,nobedrock \
		liteprovider,nogoogle \
		liteprovider,nobedrock,nogoogle; do
		echo "== go build -tags '$combo' ."
		go build -tags "$combo" -o "$BUILD_OUT" .
		echo "== go test -tags '$combo' ./internal/agent/parity ./internal/agent/liteprovider/anthropic"
		go test -tags "$combo" ./internal/agent/parity ./internal/agent/liteprovider/anthropic
	done

	pkgs="$(existing_pkgs "$(pkgs_for_tag liteprovider)")"
	echo "== go test -tags liteprovider $pkgs"
	# shellcheck disable=SC2086 # $pkgs is an intentional word list.
	go test -tags liteprovider $pkgs

	check_lite_deps
}

mode="${1:-}"

if [ "$mode" = "--all" ]; then
	echo "== go build -tags '$ALL_TAGS' ."
	go build -tags "$ALL_TAGS" -o "$BUILD_OUT" .
	echo "== go test -tags '$ALL_TAGS' ./..."
	go test -tags "$ALL_TAGS" ./...
	check_lite_deps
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
	check_lite_deps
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

check_lite

echo "all build-tag checks passed"
