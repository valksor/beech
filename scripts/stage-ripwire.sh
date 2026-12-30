#!/bin/sh
# Stage the pinned release for one Beech target. Check the archive before unpacking it.
set -eu
if [ "$#" -ne 2 ]; then
	echo 'usage: scripts/stage-ripwire.sh <darwin/arm64|linux/arm64|linux/amd64> <directory>' >&2
	exit 2
fi
case $1 in
	darwin/arm64) platform=macos-arm64; digest=ebccac0f083dd370c7c9c4262363a5963757f98a2a3bbb8b08688c702eac1d8e ;;
	linux/arm64) platform=linux-arm64; digest=9530adc7252e69f49323eb5ba2d32a3dcf520a3a7a1aea7b5293edaaeb0480ea ;;
	linux/amd64) platform=linux-x64; digest=96d9d14467af645f0d1183a19b52b71292d02b59e28fbcac1cd6c508c07df14b ;;
	*) echo "Unsupported Ripwire target: $1" >&2; exit 2 ;;
esac
root=$(CDPATH='' cd "$(dirname "$0")/.." && pwd)
mkdir -p "$2"
target=$(CDPATH='' cd "$2" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
name=ripwire-0.7.3-$platform
curl --fail --location --silent --show-error --proto '=https' --proto-redir '=https' \
	"https://github.com/redhat-et/ripwire/releases/download/v0.7.3/$name.tar.gz" -o "$work/archive.tar.gz"
if command -v sha256sum >/dev/null; then
	actual=$(sha256sum "$work/archive.tar.gz")
else
	actual=$(shasum -a 256 "$work/archive.tar.gz")
fi
[ "${actual%% *}" = "$digest" ] || { echo "Ripwire archive checksum mismatch: $platform" >&2; exit 1; }
tar -xzf "$work/archive.tar.gz" -C "$work" "$name/ripwire" "$name/LICENSE"
test -f "$work/$name/ripwire" && test ! -L "$work/$name/ripwire"
test -f "$work/$name/LICENSE" && test ! -L "$work/$name/LICENSE"
rm -rf "$target/libexec/ripwire"
mkdir -p "$target/libexec/ripwire"
cp "$work/$name/ripwire" "$work/$name/LICENSE" "$target/libexec/ripwire/"
chmod 755 "$target/libexec/ripwire/ripwire"
cp -R "$root/scripts/ripwire-notices" "$target/libexec/ripwire/notices"
(cd "$root/scripts/ripwire-notices" && find . -type f) >"$work/notices"
sed 's|^\./||' "$work/notices" | LC_ALL=C sort >"$target/libexec/ripwire/NOTICE-INVENTORY"
