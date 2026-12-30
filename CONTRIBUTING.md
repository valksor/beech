# Work on Beech

## Build and test

You need the Go version of [`go.mod`](go.mod), and on Linux `bwrap`.

```
go build -o beech ./cmd/beech
scripts/stage-ripwire.sh "$(go env GOOS)/$(go env GOARCH)" .
BEECH_HOME=/dev/null/none go test -race ./...
.github/scripts/lint.sh
```

- `BEECH_HOME` keeps the tests away from your own Beech.
- `lint.sh` needs `shellcheck`, and gets the other tools itself.
- After a change of `go.mod`, run `go run ./internal/tools/notices`.
- `scripts/build.sh 1.0.0` downloads and verifies Ripwire 0.7.3, then builds the archives of version 1.0.0 into `dist/`.
- `scripts/stage-ripwire.sh "$(go env GOOS)/$(go env GOARCH)" .` stages the scanner beside a source build.
- When the Ripwire pin changes, update the archive checksums in `scripts/stage-ripwire.sh` and the binary checksums in `internal/ripscan/scan.go`. Refresh `scripts/ripwire-notices/` from the pinned source tree.
- Update the layout and fingerprint in `internal/ripscan/signed.go` from the original macOS arm64 scanner after you check both checksums. Take the load command count from `otool -hv`. Use `otool -l` to find `__LINKEDIT` and `LC_CODE_SIGNATURE`. For each command, get its file offset by adding the preceding `cmdsize` values to the 32-byte Mach-O header. Use `__LINKEDIT.fileoff` as the segment start and `LC_CODE_SIGNATURE.dataoff` as the signature start. Copy the bytes before the signature. Zero eight bytes at offsets 32 and 48 into the segment command and four bytes at offset 12 into the signature command. Hash that copy with SHA-256 and update the pin. Run the macOS release smoke test to check the original and the re-signed scanner.
- For the signature rejection tests, set `BEECH_TEST_RIPWIRE` to the absolute path of the original macOS arm64 scanner and run `go test -race ./internal/ripscan`. The tests sign and change copies in a temporary directory.

## The changelog

Each change adds an entry in the same push. [changelog/README.md](changelog/README.md) has the format.

## Releases

The hosted pull request workflow is ready for local validation. Before
publishing it, verify that the repository cannot schedule PR-authored workflows
on shared or signing runners. Restrict those runner groups to trusted workflows
and refs, or remove the repository's access to unrestricted runners.

Each push to `master` becomes a pre-release when the macOS and Linux tests pass. It becomes a stable release after Apple notarizes the macOS programs. The first line of the last commit message selects the version:

| First line | Step |
|---|---|
| Has `[major]` | 1.4.2 to 2.0.0 |
| Has `[minor]` | 1.4.2 to 1.5.0 |
| Has neither | 1.4.2 to 1.4.3 |

The workflow adds the section of the version to `CHANGELOG.md` and commits that to `master`. Then it sets the tag and publishes. So pull before your next commit.

- The tag is on that commit. The programs are built from the commit before it, and `beech version` shows that one.
- A merge of an update by Dependabot is also a release.
- While one release runs, the next push waits. A newer push takes the place of a waiting one and has its changes too, but not its `[minor]` or `[major]`.
- A push after the start of a run stops that release, because `master` has moved on. The newer push makes the release.
- The release checks a source scan from each archive before publication. The signed macOS and Linux amd64 archives run on GitHub-hosted runners.
- `SHA256SUMS` detects damaged downloads. GitHub attests the signed macOS archive, and Homebrew verifies that attestation before updating the cask.

### macOS signing

In the org runner group `signing`, allow `valksor/beech/.github/workflows/package-release.yml@refs/heads/master`. Beech uses the existing `macos-signing` runner. It signs the two executables with Developer ID and sends them to Apple without running them.

Create the GitHub environment `release-signing` and limit its deployments to `master` before adding the secrets. Store the secrets in that environment. Use the same names as Margrave and Sleepky:

- `MACOS_CERT_P12` and `MACOS_CERT_PASSWORD` hold the base64 Developer ID Application certificate with its private key, and the password for the export.
- `APPLE_API_KEY_P8` holds the base64 App Store Connect team key with the Developer role. `APPLE_API_KEY_ID` and `APPLE_API_ISSUER_ID` hold its IDs.

Keep jobs that share the signing runner's macOS account within the same trust boundary. The release runs the signed bundle on a GitHub-hosted Mac. A separate hosted job waits for Apple's verdict so later releases can build while Apple checks the previous release.

For the first stable release, download its macOS tarball in a browser on a clean Mac. Unpack it and keep its download quarantine in place. Run `beech version` and add a source to a fresh Beech home to exercise Ripwire. Both operations should work with internet access and without a Gatekeeper override.

### When a release stops

Before publication, rerun failed jobs in **Release** while their build notes, build archives and signed files still exist. Each artifact expires three days after upload. The earliest expiry of the files the failed job needs is its deadline. A retry completes a matching draft or verifies a matching pre-release. It rejects a tag or asset that differs from the original build.

After publication, rerun failed jobs in **Notarize release** before the signing record expires. Its three days start at the record's upload. A timeout can be retried with the same submission. If Apple rejects it, check the notarization log and release the fix as a new version. Release a new version if the artifacts expire or the notarization workflow changes after the build.

If a newer push takes the place of a failed release, the next stable release includes changes from versions that users skipped.

To test without a release, start the workflow `CI` by hand.
