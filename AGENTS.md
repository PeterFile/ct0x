# Agent Workspace

- Backend: Go. Keep one local process and SQLite; do not introduce microservices.
- Product authority: `PRD.md`. System invariants: `docs/invariants.md`. Target architecture: `docs/architecture.md`. Parallel execution plan: `docs/plans/waves.md`. CI checks: `docs/ci.md`. Superseded decision summary: `docs/adr/0001-architecture-convergence.md`.
- Main branch is `master`. Use an isolated branch/worktree for each slice. Do not edit another worker's owned paths or revert its changes.
- Never commit `.local/`, runtime databases, agent sessions, credentials, or personal configuration. Local progress is `.local/progress/development.md`.
- Keep message visibility separate from model wakeups, message persistence separate from delivery acknowledgements, and task submission separate from acceptance.
- An unknown external execution must remain unknown until reconciled. A cancellation request does not release resources before a terminal receipt.
- Bind tool identity to the server's execution session; model arguments cannot choose the caller, project/channel, or grants.
- Provider credentials remain with the original CLI. Discovery must not run paid model probes or mutate authentication.
- Tests for persistence, retry, cross-project/cross-channel isolation, resource locking, and unknown outcomes are release gates. Record benchmarks before changing proven performance behavior.
- Product UI and errors should be Chinese; code, identifiers, and code comments should be English.

## Pull requests

- Open one PR per independently complete, verifiable task. Keep production additions within 5,000 lines. Let task boundaries determine PR size. For a larger indivisible change, apply `pr-size-exception` and explain the reason on a `Size waiver:` line under `## Scope`.
- Use `type(scope): subject` for the title. Fill in `## Why`, `## What changed`, and `## Verification` in the body. Fix review findings on the affected PR and land it before starting a dependent slice.
- Squash merge to `master` after the current PR head passes the required checks. CI must cover the full Go race suite and the web checks. Target completion within 10 minutes of the PR CI run being created.
- Keep real-machine evidence under `.local/evidence/<slice>/`. Record the tested commit, OS and tool versions, exact commands, exit results, and paths to raw receipts, logs, and screenshots. Link to sanitized evidence in the PR when it can be shared. Keep credentials out of evidence and keep `.local/` out of Git.
