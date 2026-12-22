#!/usr/bin/env bash
# sdlc-launcher.sh — resolves, downloads (on first use), verifies, and execs
# the platform-specific "sdlc" binary for the plugin's own version.
#
# Invoked by:
#   .mcp.json          -> args: ["mcp"]
#   hooks/hooks.json    -> args: ["hook", "<name>"]
#
# Contract: this script must never hang and must never leave a Claude Code
# session blocked. Any failure while resolving/downloading/verifying the
# binary (missing plugin.json, unsupported checksum, network failure, lock
# contention that never clears) fails OPEN: it prints a short diagnostic to
# stderr and exits 0. Hooks then degrade silently and MCP simply retries on
# the next connect attempt. The one exception is an unsupported OS/arch,
# which is a permanent local condition (not a transient fetch failure) and
# so fails hard with a nonzero exit instead.
set -uo pipefail

REPO="rnagrodzki/sdlc-plugin"
CACHE_DIR="${SDLC_CACHE_DIR:-$HOME/.sdlc-cache}"
BIN_DIR="$CACHE_DIR/bin"
FAIL_OPEN_MSG="sdlc binary not ready — run any sdlc tool or re-open session"

# Timeout budgets are mode-dependent. "hook" invocations run inside a
# Claude Code hook budget as tight as 10 s (hooks/hooks.json `timeout` is in
# seconds; the tightest entries use 10) — on a
# cold cache they must fail open fast rather than attempt a real download,
# so a stalled/slow network degrades to the not-ready message instead of
# the hook being killed mid-download. "mcp" connects have no such budget
# and are the path relied on to actually complete a cold download (a hook
# that fails open now succeeds on the next MCP connect once the fetch has
# finished in the background of a later invocation).
case "${1:-}" in
  hook)
    DEFAULT_LOCK_TIMEOUT_S=1
    DEFAULT_CURL_CONNECT_TIMEOUT_S=1
    DEFAULT_CURL_MAX_TIME_S=1
    ;;
  *)
    # The release binary itself (not just this script) runs ~15MB
    # unstripped — on a slow connection (corporate VPN, hotel wifi, ~5-10
    # Mbps) a cold download alone can take 15-25s. 15s here left no margin
    # and would fail-open (never completing) on such networks. 60s gives
    # real headroom down to ~2 Mbps; the matching lock timeout is set just
    # above it so a concurrent connect waits for an in-flight download to
    # finish instead of needlessly failing open and re-fetching later.
    DEFAULT_LOCK_TIMEOUT_S=65
    DEFAULT_CURL_CONNECT_TIMEOUT_S=5
    DEFAULT_CURL_MAX_TIME_S=60
    ;;
esac
LOCK_TIMEOUT_S="${SDLC_LAUNCHER_LOCK_TIMEOUT_S:-$DEFAULT_LOCK_TIMEOUT_S}"
CURL_CONNECT_TIMEOUT_S="${SDLC_LAUNCHER_CURL_CONNECT_TIMEOUT_S:-$DEFAULT_CURL_CONNECT_TIMEOUT_S}"
CURL_MAX_TIME_S="${SDLC_LAUNCHER_CURL_MAX_TIME_S:-$DEFAULT_CURL_MAX_TIME_S}"
LOCK_POLL_S=0.2
VERSION_TEXT_MAX=64

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
PLUGIN_ROOT="$(cd "$SCRIPT_DIR/.." >/dev/null 2>&1 && pwd)"
PLUGIN_JSON="$PLUGIN_ROOT/.claude-plugin/plugin.json"

# fail_open prints an optional detail line plus the standard fail-open
# message, then exits 0 so the caller (a hook or MCP connect) never blocks.
fail_open() {
  if [ -n "${1:-}" ]; then
    echo "sdlc-launcher: $1" >&2
  fi
  echo "$FAIL_OPEN_MSG" >&2
  exit 0
}

# fail_hard is only used for permanent, non-transient local problems
# (unsupported OS/arch) where retrying later can never help.
fail_hard() {
  echo "sdlc-launcher: $1" >&2
  exit 1
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# binary_version prints the version of a binary, or <unreadable>.
# Shape check only: a value that is not a semver of 64 bytes or fewer
# never reaches stderr. A binary that exits nonzero is unreadable too, even
# when it printed a version (pipefail carries its status through the pipe).
# tr turns NUL into a character that the shape check rejects, because bash
# would drop the NUL from the captured text.
binary_version() {
  local out line v
  out="$("$1" version </dev/null 2>/dev/null | LC_ALL=C tr '\000' '?')" || out=""
  line="${out%%$'\n'*}"
  v="${line#sdlc v}"; v="${v%% *}"
  if [ "$v" != "$line" ] && [ "${#v}" -le "$VERSION_TEXT_MAX" ] \
    && printf '%s' "$v" | LC_ALL=C grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'; then
    printf '%s' "$v"
  else
    printf '<unreadable>'
  fi
}

# --- 1. VERSION (from .claude-plugin/plugin.json, no jq dependency) --------
if [ ! -f "$PLUGIN_JSON" ]; then
  fail_open "plugin.json not found at $PLUGIN_JSON"
fi

VERSION="$(grep -m1 '"version"' "$PLUGIN_JSON" | sed -E 's/.*"version"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/')"
if [ -z "$VERSION" ]; then
  fail_open "could not read version from $PLUGIN_JSON"
fi

# --- OS/arch detection ------------------------------------------------------
UNAME_S="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$UNAME_S" in
  darwin) OS="darwin" ;;
  linux) OS="linux" ;;
  *) fail_hard "unsupported OS: $(uname -s)" ;;
esac

UNAME_M="$(uname -m)"
case "$UNAME_M" in
  x86_64) ARCH="amd64" ;;
  arm64 | aarch64) ARCH="arm64" ;;
  *) fail_hard "unsupported architecture: $UNAME_M" ;;
esac

# --- 2. BIN ------------------------------------------------------------------
ASSET="sdlc-${VERSION}-${OS}-${ARCH}"
BIN_PATH="$BIN_DIR/$ASSET"

# --- 3. download if missing ---------------------------------------------------
if [ ! -x "$BIN_PATH" ]; then
  mkdir -p "$BIN_DIR" 2>/dev/null || fail_open "could not create cache dir $BIN_DIR"

  # The lock is a file that bash creates with noclobber: the shell opens it
  # with O_CREAT|O_EXCL, so only one process can create it. Do not use
  # mkdir for this lock: uutils coreutils mkdir (the default on Ubuntu
  # 26.04) can report success to two processes that create the same
  # directory at the same time.
  #
  # Known limitation: the lock has no owner/liveness check. If a launcher
  # holding this lock is SIGKILLed, the trap below never fires and
  # LOCK_FILE is left behind permanently. Every later invocation then waits
  # out LOCK_TIMEOUT_S and fails open (safe — never hangs a session) until
  # someone manually removes LOCK_FILE. No automatic staleness recovery is
  # implemented; a PID-liveness check would add real complexity for a rare
  # failure mode (a launcher killed mid-download), so this is accepted as-is.
  LOCK_FILE="$BIN_DIR/.fetch-${VERSION}.lock"
  LOCK_ACQUIRED=0
  LOCK_WAITED_MS=0
  LOCK_TIMEOUT_MS=$((LOCK_TIMEOUT_S * 1000))
  LOCK_POLL_MS=200

  while [ "$LOCK_WAITED_MS" -lt "$LOCK_TIMEOUT_MS" ]; do
    if (set -o noclobber; : >"$LOCK_FILE") 2>/dev/null; then
      LOCK_ACQUIRED=1
      break
    fi
    sleep "$LOCK_POLL_S"
    LOCK_WAITED_MS=$((LOCK_WAITED_MS + LOCK_POLL_MS))
  done

  if [ "$LOCK_ACQUIRED" -ne 1 ]; then
    fail_open "timed out waiting for fetch lock $LOCK_FILE"
  fi

  # From here on, release the lock on every exit path (success, error, or an
  # interrupt) so a killed launcher never leaves a permanently stuck lock.
  trap 'rm -f "$LOCK_FILE"' EXIT INT TERM

  # A concurrent fetcher may have finished the download while we were
  # waiting for the lock — recheck before fetching again.
  if [ ! -x "$BIN_PATH" ]; then
    TMP_DIR="$(mktemp -d "$BIN_DIR/.tmp-XXXXXX" 2>/dev/null)" || fail_open "could not create temp dir under $BIN_DIR"

    ASSET_URL="https://github.com/${REPO}/releases/download/v${VERSION}/${ASSET}"
    CHECKSUMS_URL="https://github.com/${REPO}/releases/download/v${VERSION}/checksums.txt"
    TMP_BIN="$TMP_DIR/$ASSET"
    TMP_SUMS="$TMP_DIR/checksums.txt"

    if ! curl --fail --silent --show-error --location \
      --connect-timeout "$CURL_CONNECT_TIMEOUT_S" --max-time "$CURL_MAX_TIME_S" \
      --output "$TMP_BIN" "$ASSET_URL"; then
      rm -rf "$TMP_DIR"
      fail_open "download failed: $ASSET_URL"
    fi

    if ! curl --fail --silent --show-error --location \
      --connect-timeout "$CURL_CONNECT_TIMEOUT_S" --max-time "$CURL_MAX_TIME_S" \
      --output "$TMP_SUMS" "$CHECKSUMS_URL"; then
      rm -rf "$TMP_DIR"
      fail_open "download failed: $CHECKSUMS_URL"
    fi

    EXPECTED_SUM="$(grep " ${ASSET}\$" "$TMP_SUMS" 2>/dev/null | awk '{print $1}' | head -n1)"
    if [ -z "$EXPECTED_SUM" ]; then
      rm -rf "$TMP_DIR"
      fail_open "no checksum entry for $ASSET in checksums.txt"
    fi

    ACTUAL_SUM="$(sha256_of "$TMP_BIN")"
    if [ "$ACTUAL_SUM" != "$EXPECTED_SUM" ]; then
      rm -rf "$TMP_DIR"
      fail_open "checksum mismatch for $ASSET (expected $EXPECTED_SUM, got $ACTUAL_SUM) — download aborted, nothing cached"
    fi

    chmod +x "$TMP_BIN" # must happen before the rename — see step 4

    # A release asset can carry the wrong build. Ask the binary itself before
    # it is cached: a cached binary is never checked again. Re-sign first, or
    # Gatekeeper kills the fresh file on this run (see step 4). Step 4 signs
    # the cached path again and writes the sentinel.
    if [ "$OS" = "darwin" ] && command -v codesign >/dev/null 2>&1; then
      xattr -d com.apple.quarantine "$TMP_BIN" >/dev/null 2>&1 || true
      xattr -d com.apple.provenance "$TMP_BIN" >/dev/null 2>&1 || true
      codesign --force --deep --sign - "$TMP_BIN" >/dev/null 2>&1 || true
    fi
    BIN_VERSION="$(binary_version "$TMP_BIN")"
    if [ "$BIN_VERSION" != "$VERSION" ]; then
      rm -rf "$TMP_DIR"
      fail_open "downloaded binary reports version $BIN_VERSION, plugin.json says $VERSION; refusing to cache it"
    fi

    mv "$TMP_BIN" "$BIN_PATH" # same filesystem as TMP_DIR -> atomic rename
    rm -rf "$TMP_DIR"
  fi

  rm -f "$LOCK_FILE"
  trap - EXIT INT TERM
fi

# --- 4. macOS Gatekeeper self-heal ------------------------------------------
# A binary fetched via curl carries com.apple.provenance/quarantine metadata
# that makes Gatekeeper SIGKILL it on exec on arm64/Sequoia+ even though the
# Go toolchain already gave it a valid ad-hoc signature — there is no GUI in
# a headless MCP/hook context to click through the "cannot verify developer"
# prompt. Re-signing ad-hoc locally clears the provenance association and
# lets it run. Idempotent via a sentinel file next to the binary (skips the
# cost on every later invocation); best-effort — codesign being absent or
# failing (e.g. on Linux, or a non-Mach-O test fixture) never blocks exec,
# matching this script's fail-open contract.
if [ "$OS" = "darwin" ] && [ ! -f "$BIN_PATH.signed" ] && command -v codesign >/dev/null 2>&1; then
  xattr -d com.apple.quarantine "$BIN_PATH" >/dev/null 2>&1 || true
  xattr -d com.apple.provenance "$BIN_PATH" >/dev/null 2>&1 || true
  if codesign --force --deep --sign - "$BIN_PATH" >/dev/null 2>&1; then
    touch "$BIN_PATH.signed" 2>/dev/null || true
  fi
fi

# --- 5. exec -------------------------------------------------------------------
if [ ! -x "$BIN_PATH" ]; then
  fail_open "cached binary missing or not executable: $BIN_PATH"
fi

exec "$BIN_PATH" "$@"
