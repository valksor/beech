#!/bin/sh
# Builds Beech for macOS and Linux into dist/: an archive for each system, and the checksums. The argument is the version.
set -eu

if [ $# -ne 1 ]; then
	echo "usage: scripts/build.sh <version>" >&2
	exit 2
fi
version=$1
case $version in
'' | *[!A-Za-z0-9._+-]*)
	echo "A version has only letters, digits, '.', '_', '+' and '-'." >&2
	exit 2
	;;
esac

cd "$(dirname "$0")/.."
mkdir -p dist
# Only what this script writes, so that a failed build leaves no old file behind.
rm -f dist/beech-* dist/SHA256SUMS

folder=$(mktemp -d)
trap 'rm -rf "$folder"' EXIT
go run ./internal/tools/notices "$folder/THIRD_PARTY_NOTICES.md"
cp LICENSE "$folder/LICENSE"

for platform in darwin/arm64 linux/arm64 linux/amd64; do
	os=${platform%/*}
	arch=${platform#*/}
	rm -rf "$folder/libexec"
	scripts/stage-ripwire.sh "$platform" "$folder"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-X github.com/valksor/beech/internal/buildinfo.Version=$version" \
		-o "$folder/beech" ./cmd/beech
	# The variable keeps the tar of macOS from adding files of its own.
	COPYFILE_DISABLE=1 tar -czf "dist/beech-v$version-$os-$arch.tar.gz" -C "$folder" \
		beech LICENSE THIRD_PARTY_NOTICES.md libexec/ripwire
done

cd dist
if command -v sha256sum >/dev/null; then
	sha256sum beech-* >SHA256SUMS
else
	shasum -a 256 beech-* >SHA256SUMS
fi
