#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
case "${1:-}" in
  race)
    TMPDIR=$(cd -- "${TMPDIR:-/tmp}" && pwd -P)
    export TMPDIR
    exec python3 .github/scripts/go_race.py local "${@:2}"
    ;;
  package)
    (cd web && npm run build)
    exec go build ./cmd/workspace
    ;;
  worktree-browser)
    (cd web && npm run build)
    export AW_RUN_WORKTREE_E2E=1
    exec python3 .github/scripts/go_required.py ./internal/platform \
      TestWorktreeWriteUsesPrivateAttemptRoot TestProjectWorkspaceBrowser
    ;;
  chat-browser)
    (cd web && npm run build)
    export AW_RUN_LIVE_CHAT_E2E=1
    exec python3 .github/scripts/go_required.py ./internal/platform \
      TestLiveChatBrowser
    ;;
  ci-duration)
    gh run view "${2:?requires a PR run ID}" --json createdAt,event,jobs | jq -er '
      [.jobs[] | select(.name == "go" or .name == "web")] as $jobs |
      if .event != "pull_request" or ($jobs | map(.name) | sort) != ["go","web"]
        or any($jobs[]; .status != "completed") then error("requires a completed PR run with go and web")
      else
        (($jobs | map(.completedAt | fromdateiso8601) | max) - (.createdAt | fromdateiso8601)) as $seconds |
        if $seconds <= 600 then "\($seconds)s / 600s"
        else error("\($seconds)s exceeds 600s") end
      end'
    ;;
  darwin-volume)
    [[ $(uname -s) == Darwin ]] || { echo 'Requires macOS' >&2; exit 1; }
    AW_NATIVE_CODEX_EXECUTABLE=${AW_NATIVE_CODEX_EXECUTABLE:-$(command -v codex || true)}
    [[ -x "$AW_NATIVE_CODEX_EXECUTABLE" ]] || { echo 'Requires an installed Codex executable' >&2; exit 1; }
    export AW_NATIVE_CODEX_EXECUTABLE AW_TEST_DARWIN_VOLUME=1
    AW_DARWIN_CODEX_FIXTURE_ROOT=$(mktemp -d /private/tmp/aw-codex-volume.XXXXXX)
    export AW_DARWIN_CODEX_FIXTURE_ROOT
    trap 'rmdir "$AW_DARWIN_CODEX_FIXTURE_ROOT" 2>/dev/null || echo "Retained fixture: $AW_DARWIN_CODEX_FIXTURE_ROOT" >&2' EXIT
    go test -p=1 -count=1 -v -run '^(TestDarwinNativeCodex.*|TestDarwinWorktreeVolumeReal|TestProductMacOSVolume.*|TestRegistryForwardsWorktreeVolumeExecution)$' ./internal/workspacefs ./internal/platform ./internal/provider
    ;;
  *)
    echo 'usage: verify_local.sh race|package|worktree-browser|chat-browser|darwin-volume|ci-duration RUN_ID' >&2
    exit 2
    ;;
esac
