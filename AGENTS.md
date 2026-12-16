# Agent Workspace

Use an isolated worktree for each independently verifiable change. Write user-facing UI and errors in Chinese. Record a baseline before changing proven performance behavior.

## PR delivery

By default, you may push task branches, open pull requests, and merge them.

Scope each PR to one complete feature or fix that can be reviewed and verified independently and keeps the main branch usable. Keep related changes together and split unrelated work into separate PRs. Update tests and `PRD.md` alongside the change, include verification results, and open a non-draft PR as soon as the work is ready.

Run CI in parallel for independent PRs and merge each as soon as it meets all merge requirements. Start dependent work from the latest main branch as soon as its prerequisites merge. Continue until the full scope is delivered.
