# Magpie attribution

The CLI discovery code adapts Magpie's executable lookup, version-directory ordering, wrapper parsing, and package-version discovery. It also adapts Magpie's `binsOwn` and editor launcher checks. Copyright (c) 2026 yetone. The original MIT text is in [LICENSE.magpie](LICENSE.magpie).

The upstream source is pinned to commit `fd3f46f035fbac183b57b6d7c441bb6d0f0f1293` in [Magpie](https://github.com/yetone/magpie/tree/fd3f46f035fbac183b57b6d7c441bb6d0f0f1293). The relevant files are `internal/proc/find.go`, `look.go`, `path_other.go`, `nodever.go`, `wrapper.go`, `version.go`, `internal/agent/agent.go`, and `internal/agent/agents.go`.

## Read-only discovery

`LoginPath` combines the inherited absolute PATH entries and platform defaults. On macOS it also reads `/etc/paths` and `/etc/paths.d`. `UserPath` includes known install directories and returns the result without mutating the process environment. Discovery checks installed Homebrew formula versions under known Cellar directories. A directory configured only in a login profile or `.npmrc` becomes visible through an inherited PATH entry, an absolute installer environment setting, or an explicit path. See `TestDiscoveryPathsAreStatic` and `TestFindToolsEnumeratesVersionManagers`.

`Unwrap` resolves supported mise and rtx wrappers against their installed directories. A versionless wrapper selects the highest visible installed version in the matched tool directory. A pinned wrapper needs a matching installation. Shell-dependent activation, project config, and other dynamic settings can select a different version. See `TestUnwrapUsesStaticMiseAndRtxInstallations`.

Static package or installer metadata can provide a version for any discovered CLI. The explicit native policy may start a trusted Pi or Codex binary with `--version` in a minimal child environment. Unknown versions are empty. Definitive failed probes stay cached until the executable changes or `Forget` runs. Timeouts can be retried. See `TestVersionReadsOnlyOwnedMetadataBeforeProbing`, `TestVersionPolicyDeniesOtherCLIsAndShellLaunchers`, and `TestVersionFailureCacheAndTimeout`.

The OpenCode fallback directory and v2 platform package names follow the [OpenCode v2.0.0 installer](https://github.com/anomalyco/opencode/blob/v2.0.0/install). See `TestOpenCodeInstallPathsAreReadOnly`.
