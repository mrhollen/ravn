#!/usr/bin/env bash
# lint.sh — CI onion-layering lint step.
#
# Invoked from BOTH .github/workflows/ci.yml and .forgejo/workflows/ci.yml
# (identical steps, mirrored on purpose) so the two pipelines cannot drift.
# Runs golangci-lint with ONLY depguard enabled (.golangci.yml) to enforce the
# dependency rules in docs/ARCHITECTURE.md §2 (domain = stdlib only; application
# = domain+stdlib+neutral leaves; infrastructure = domain+application +
# stdlib/third-party; adapters never import infrastructure — except the two
# documented, file-scoped apiclient edges; cmd/* stay unrestricted composition
# roots).
#
# golangci-lint is PINNED (v2.15.0). If it is already on PATH it is used as-is;
# otherwise the pinned release tarball is downloaded for the host architecture
# and installed into a per-run temp dir (never into the repo).
#
# Exit codes: 0 = zero depguard violations; 1 = violations or tooling failure.

set -euo pipefail

GOLANGCI_VERSION="${GOLANGCI_VERSION:-v2.15.0}"
TMP_DIR="$(mktemp -d -t golangci-lint.XXXXXX)"
trap 'rm -rf "$TMP_DIR"' EXIT
BIN_DIR="$TMP_DIR/bin"

if command -v golangci-lint >/dev/null 2>&1; then
  echo "Using golangci-lint on PATH: $(golangci-lint version 2>&1 | head -1)"
else
  OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
  ARCH="$(uname -m)"
  case "$ARCH" in
    x86_64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) echo "lint.sh: unsupported architecture '$ARCH'" >&2; exit 1 ;;
  esac
  URL="https://github.com/golangci/golangci-lint/releases/download/${GOLANGCI_VERSION}/golangci-lint-${GOLANGCI_VERSION#v}-${OS}-${ARCH}.tar.gz"
  echo "Installing golangci-lint ${GOLANGCI_VERSION} (${OS}/${ARCH}) into ${BIN_DIR} ..."
  mkdir -p "$BIN_DIR"
  TMP_TAR="$TMP_DIR/golangci-lint.tar.gz"
  curl -fsSL "$URL" -o "$TMP_TAR"
  tar -xzf "$TMP_TAR" -C "$TMP_DIR" --wildcards "*/golangci-lint"
  cp "$TMP_DIR/golangci-lint-${GOLANGCI_VERSION#v}-${OS}-${ARCH}/golangci-lint" "$BIN_DIR/golangci-lint"
  chmod 0755 "$BIN_DIR/golangci-lint"
  export PATH="$BIN_DIR:$PATH"
  echo "Installed: $(golangci-lint version 2>&1 | head -1)"
fi

echo "--- Enforcing onion layering (depguard) ---"
golangci-lint run -c .golangci.yml ./...
echo "depguard lint: PASS"
