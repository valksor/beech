# Work on Beech

## Build and test

You need the Go version of [`go.mod`](go.mod), and on Linux `bwrap`.

```
go build -o beech ./cmd/beech
BEECH_HOME=/dev/null/none go test -race ./...
.github/scripts/lint.sh
```

- `BEECH_HOME` keeps the tests away from your own Beech.
- `lint.sh` needs `shellcheck`, and gets the other tools itself.
- After a change of `go.mod`, run `go run ./internal/tools/notices`.
- `scripts/build.sh 1.0.0` downloads and verifies Ripwire 0.7.3, then builds the archives of version 1.0.0 into `dist/`.
- `scripts/stage-ripwire.sh "$(go env GOOS)/$(go env GOARCH)" .` stages the scanner beside a source build.
- When the Ripwire pin changes, update the archive checksums in `scripts/stage-ripwire.sh` and the binary checksums in `internal/ripscan/scan.go`. Refresh `scripts/ripwire-notices/` from the pinned source tree.

## The changelog

Each change adds an entry in the same push. [changelog/README.md](changelog/README.md) has the format.

## Releases

Each push to `master` becomes a release, when all tests on macOS and Linux pass. The first line of its last commit message selects the version:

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
- The release checks a source scan from each archive before publication. Linux amd64 uses a GitHub-hosted runner.
- The programs are not signed. `SHA256SUMS` shows a damaged download, not who built it.

### When a release stops

| `master` has the commit `Release <version>` | What to do |
|---|---|
| No | Nothing is published. Push the repair with an entry of its own, and with `[minor]` or `[major]` again if you need it |
| Yes, and it is the last commit | Do not push. Run the failed jobs again within 3 days: they use the same commit and the same files |
| Yes, and it does not help or there are newer commits | That version stays without a release. The next push takes the next version and repeats its entries. Remove the draft of the old one, if there is one |

To test without a release, start the workflow `CI` by hand.
