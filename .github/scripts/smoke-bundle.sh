#!/bin/sh
# Run a source review through the unpacked release and check its scanner warning before approval.
set -eu
if [ "$#" -ne 3 ]; then
	echo 'usage: smoke-bundle.sh <archive> <version> <commit>' >&2
	exit 2
fi
archive=$1
version=$2
commit=$3
work=$(mktemp -d)
cleanup() {
	# Beech seals the installed snapshots. Restore write access before removing the test directory.
	find "$work" -type d -exec chmod u+w {} +
	rm -rf "$work"
}
trap cleanup EXIT
mkdir "$work/bundle" "$work/repo"
tar -xzf "$archive" -C "$work/bundle"
test -f "$work/bundle/beech" && test ! -L "$work/bundle/beech"
test -f "$work/bundle/libexec/ripwire/ripwire" && test ! -L "$work/bundle/libexec/ripwire/ripwire"
test -x "$work/bundle/libexec/ripwire/ripwire"
test -s "$work/bundle/libexec/ripwire/LICENSE"
test -s "$work/bundle/libexec/ripwire/notices/THIRD_PARTY.md"
test -s "$work/bundle/libexec/ripwire/notices/third_party/deps/elixir/NOTICE"
test -s "$work/bundle/libexec/ripwire/notices/third_party/deps/tree_sitter/lib/src/unicode/LICENSE"
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in arm64|aarch64) arch=arm64 ;; x86_64) arch=amd64 ;; *) exit 1 ;; esac
test "$("$work/bundle/beech" version)" = "beech $version, commit $commit, $os/$arch"
local_package=$work/repo/plugins/local
external_package=$work/external
mkdir -p "$work/repo/.claude-plugin" "$local_package/.claude-plugin" "$local_package/agents" \
	"$external_package/.claude-plugin" "$external_package/agents"
printf '{"name":"local","version":"1.0.0"}\n' >"$local_package/.claude-plugin/plugin.json"
printf '{"name":"external","version":"1.0.0"}\n' >"$external_package/.claude-plugin/plugin.json"
cp testdata/example/plugins/seeds/agents/sower.md "$local_package/agents/local-sower.md"
cp testdata/example/plugins/seeds/agents/sower.md "$external_package/agents/external-sower.md"
external_json=$(printf '%s' "$external_package" | sed 's/[\\"]/\\&/g')
printf '{"name":"garden","plugins":[{"name":"local","source":"./plugins/local"},{"name":"external","source":{"source":"url","url":"%s"}}]}\n' \
	"$external_json" >"$work/repo/.claude-plugin/marketplace.json"
for repo in "$work/repo" "$external_package"; do
	git -C "$repo" init -q
	git -C "$repo" add -A
	git -C "$repo" -c user.name='Beech smoke' -c user.email=smoke@example.invalid commit -qm fixture
done
BUNDLE_BEECH=$work/bundle/beech SMOKE_REPO=$work/repo
export BUNDLE_BEECH SMOKE_REPO
# Hold the pipe open until Beech prints the result. macOS script otherwise sends EOF before the answer.
feed() {
	count=0
	while ! grep -q 'Type yes' "$work/output" 2>/dev/null; do
		grep -q '^beech:' "$work/output" 2>/dev/null && return 1
		[ "$count" -lt 120 ] || return 1
		count=$((count + 1))
		sleep 1
	done
	printf 'yes\n'
	count=0
	while ! grep -q 'Added the marketplace garden' "$work/output" 2>/dev/null; do
		grep -q '^beech:' "$work/output" 2>/dev/null && return 1
		[ "$count" -lt 120 ] || return 1
		count=$((count + 1))
		sleep 1
	done
}
launch() {
	if [ "$os" = darwin ]; then
		script -q /dev/null "$BUNDLE_BEECH" source add "$SMOKE_REPO"
	else
		# Variables expand inside the shell started by script.
		# shellcheck disable=SC2016
		script -q -e -c '"$BUNDLE_BEECH" source add "$SMOKE_REPO"' /dev/null
	fi
}
review() {
	BEECH_HOME=$1
	export BEECH_HOME
	mkdir "$BEECH_HOME"
	: >"$work/output"
	status=0
	feed | launch >"$work/output" 2>&1 || status=$?
	cat "$work/output"
	[ "$status" -eq 0 ]
	grep -q 'Added the marketplace garden' "$work/output"
	awk '
	/marketplaces\/garden\/.*local-sower.md.*FRONTMATTER:model-override/ { own = 1 }
	/cache\/garden\/external\/.*external-sower.md.*FRONTMATTER:model-override/ { external = 1 }
	/Type yes/ { if (!own || !external) exit 1; approved = 1 }
	END { if (!approved) exit 1 }
	' "$work/output"
}
review "$work/home"
if [ "$os" = darwin ] && [ "$arch" = arm64 ]; then
	scanner=$work/bundle/libexec/ripwire/ripwire
	original=$(shasum -a 256 "$scanner")
	/usr/bin/codesign --force --sign - --timestamp=none --options runtime --identifier beech-release-smoke "$scanner"
	resigned=$(shasum -a 256 "$scanner")
	test "$original" != "$resigned"
	review "$work/signed-home"
fi
