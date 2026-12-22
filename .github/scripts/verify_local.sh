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
    export AW_RUN_WORKTREE_E2E=1 AW_RUN_CHANGES_E2E=1 AW_RUN_WORKTREE_DISCARD_E2E=1
    exec python3 .github/scripts/go_required.py ./internal/platform \
      TestWorktreeWriteUsesPrivateAttemptRoot TestProjectWorkspaceBrowser TestDirectProjectBrowser TestParallelEditsBrowser \
      TestCumulativeWorktreeChanges TestProductWorktreeDiscardRetainsSourceAndRecoversReceipt
    ;;
  chat-browser)
    (cd web && npm run build)
    export AW_RUN_LIVE_CHAT_E2E=1 AW_RUN_SUBAREAS_E2E=1 AW_RUN_REFERENCES_E2E=1
    export AW_RUN_CHAT_ANSWERS_E2E=1 AW_RUN_CHAT_ATTACHMENTS_E2E=1 AW_RUN_CHAT_RECOVERY_E2E=1
    export AW_RUN_CONFIRM_E2E=1 AW_RUN_QUESTION_E2E=1 AW_RUN_EXPERIENCE_E2E=1
    exec python3 .github/scripts/go_required.py ./internal/platform \
      TestLiveChatBrowser TestSubareasBrowser TestSubareaHistoryBrowser TestReferencePickerBrowser TestSubareaCollaborationBrowser \
      TestFollowupBrowser TestRecallBrowser TestChatAnswersBrowser TestChatAttachmentsBrowser \
      TestChatRecoveryBrowser TestNativeConfirmBrowser TestQuestionCardsBrowser TestNativeQuestionCardsBrowser \
      TestExperienceReportBrowser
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
    export AW_TEST_DARWIN_VOLUME=1
    python3 .github/scripts/go_required.py ./internal/workspacefs TestDarwinWorktreeVolumeReal
    python3 .github/scripts/go_required.py ./internal/platform TestProductMacOSVolumeWorktree TestProductMacOSVolumeThreeWay
    python3 .github/scripts/go_required.py ./internal/provider TestRetiredNativeExecutionRejectsWorktreeVolume
    ;;
  *)
    echo 'usage: verify_local.sh race|package|worktree-browser|chat-browser|darwin-volume|ci-duration RUN_ID' >&2
    exit 2
    ;;
esac
