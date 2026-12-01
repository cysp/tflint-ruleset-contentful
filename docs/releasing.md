# Releasing the ruleset

1. Run [Prepare release PR](../.github/workflows/prepare-release-pr.yml) on `main` when you want to release. If more changes land before the release PR merges, run it again to refresh the changelog.

   ```sh
   gh workflow run prepare-release-pr.yml --repo cysp/tflint-ruleset-contentful --ref main
   ```

2. Review the version, changelog and compatibility notes. The initial version is `0.1.0`. Before v1, breaking changes increment the minor version and other changes increment the patch. Merge the release PR to approve that version.
3. The [CI workflow](../.github/workflows/ci.yml) checks the merged commit. After the `ci` gate succeeds, Release Please creates the tag and draft release, then dispatches [Publish release](../.github/workflows/release.yml) at the tag. GoReleaser uploads the platform archives and `checksums.txt` to the draft. The publisher verifies the digest of the manifest and every asset it lists, attests the archives and manifest, and publishes the reviewed notes. Additional attachments can accompany a release.
4. Check that the publisher’s installation job passes before announcing the release. It uses a fresh plugin directory and runs `tflint --init` with the published version and `signature = "attestation"`. TFLint verifies the checksum manifest’s attestation and the downloaded archive’s digest. [TFLint installer](https://github.com/terraform-linters/tflint/blob/v0.66.0/plugin/install.go)

When changing Go or its dependencies, review the modules listed by `go version -m` on the release binaries and update [third-party notices](../LICENSE-THIRD-PARTY.txt) for changes to their licenses, notices, and embedded code or data. Include applicable notices from the Go distribution. The snapshot check compares both license files in each archive with the repository copies.

## Recovery

- If CI or release preparation fails, fix the cause and rerun the failed job. If the tag or draft already exists, inspect both before retrying release creation.
- Before a manual publisher dispatch, confirm the tag resolves to the release PR’s merge commit and CI passed for that SHA. If the tag exists but the draft is missing, restore the draft with the tag as its title, the prerelease flag off and the approved release notes. Check for a publisher already running, then dispatch `gh workflow run release.yml --repo cysp/tflint-ruleset-contentful --ref vX.Y.Z` if needed.
- While the release is a draft, rerun failed publisher jobs to rebuild and verify its assets. After publication, retry a failed installation job. If the job was skipped because the publisher was interrupted, check out the published tag and run the same check with TFLint and jq on your PATH. For example, run `bash scripts/verify-install.sh 0.1.0` for `v0.1.0`. It installs into a fresh directory, verifies the attestation and checks the loaded plugin version. Preserve published assets and tags. A source or workflow correction after tagging needs a new version.
- After confirming publication, remove `autorelease: pending` from the merged release PR if it remains. Release Please can create the draft before failing to update the PR’s labels. A merged PR with that label prevents it from opening the next release PR.

## Repository setup

In repository provisioning, require the `ci` check on `main`, reserve `v*` tag creation to `cysp` and `cyspbot-releaser`, and protect those tags against updates and deletion by all actors. Keep GitHub immutable releases enabled so published archives and checksums stay pinned.

Install the `cyspbot-releaser` GitHub App on this repository with Contents and Pull requests write access. Its OIDC broker policy must authorize `prepare-release-pr.yml` for manual dispatch and `ci.yml` for push and manual dispatch. Both call `release-please.yml` on `main`. The unprotected `release-preparation` environment identifies the token-requesting job to the broker. [Broker policy](https://github.com/chikachow/github-app-token-broker-deploy/blob/main/src/token-issuance-policy.ts)
