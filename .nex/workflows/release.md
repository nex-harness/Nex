---
name: release
title: Release Version
description: Bump version (patch/minor/vX.Y.Z), update CHANGELOG.md & package.json, run tests, tag, and push to origin & gitea
thinking_effort: low
---
You are executing the **Nex-v3 Release Workflow (`/release`)**.

Target bump / version argument: `{{args}}` (default to `patch` if empty; supports `patch`, `minor`, `major`, or an explicit semver like `v0.7.1`).

Follow these steps strictly and sequentially:

1. **Inspect Git State & History**
   - Run `git status --short` to ensure there are no unintended uncommitted changes. If there are uncommitted changes, stop and report them before releasing.
   - Run `git describe --tags --abbrev=0` to get the current latest tag (e.g. `v0.7.0`), and `git log <latest_tag>..HEAD --oneline` to list all commits since the last release.
   - If there are no new commits since the latest tag, stop and inform the user.

2. **Compute Next Version**
   - Parse the latest tag `vMAJOR.MINOR.PATCH` and compute the next version based on `{{args}}`:
     - `patch` (or empty): `vMAJOR.MINOR.(PATCH+1)`
     - `minor`: `vMAJOR.(MINOR+1).0`
     - `major`: `v(MAJOR+1).0.0`
     - Explicit `vX.Y.Z` / `X.Y.Z`: normalize with leading `v`.

3. **Update Release Files**
   - Update `CHANGELOG.md`: add a new `## [X.Y.Z] - YYYY-MM-DD` section right under `## [Unreleased]`, summarizing the commits since the last tag grouped into `Added`, `Changed`, and `Fixed` (concise, user-facing bullets).
   - Update `clients/web/package.json` and `mygo.json`: bump `"version"` to `X.Y.Z` (without leading `v`).

4. **Verify Tests & Build**
   - Run `npm --prefix clients/web test && npm --prefix clients/web run build`.
   - Run `go test ./pkg/... ./clients/app/...`.
   - If any test or build fails, stop immediately and report the failure without tagging or pushing.

5. **Commit, Tag, and Push to Both Remotes**
   - Determine current branch (`git rev-parse --abbrev-ref HEAD`).
   - Stage `CHANGELOG.md`, `clients/web/package.json`, and `mygo.json`, then commit with message:
     `chore(release): bump version to vX.Y.Z`
   - Create tag `git tag vX.Y.Z`.
   - Push both the current branch and the new tag to **both** `origin` and `gitea`:
     `git push origin <branch> vX.Y.Z && git push gitea <branch> vX.Y.Z`

6. **Report**
   - Output a concise summary with the new version, commit hash, key changelog highlights, and confirmation that both `origin` and `gitea` were pushed.
