#!/bin/sh
# Builds Beech for macOS and Linux into dist/. The argument is the version.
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
rm -f dist/beech-* dist/LICENSE dist/THIRD_PARTY_NOTICES.md dist/SHA256SUMS

for os in darwin linux; do
	for arch in arm64 amd64; do
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
			-ldflags "-X github.com/valksor/beech/internal/buildinfo.Version=$version" \
			-o "dist/beech-$os-$arch" ./cmd/beech
	done
done
go run ./internal/tools/notices dist/THIRD_PARTY_NOTICES.md
cp LICENSE dist/LICENSE

cd dist
if command -v sha256sum >/dev/null; then
	sha256sum beech-* LICENSE THIRD_PARTY_NOTICES.md >SHA256SUMS
else
	shasum -a 256 beech-* LICENSE THIRD_PARTY_NOTICES.md >SHA256SUMS
fi
