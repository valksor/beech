#!/bin/sh
# Runs the tests of the sandbox by name. They skip themselves when the sandbox of the system does not work, so a skip
# that is not expected here is a failure.
set -eu

case $(uname) in
Darwin) expected='TestHereDocumentsOfLinux' ;;
Linux)
	expected='TestCheck TestHereDocuments TestKeychainService TestNoOtherProgramActs TestNoStart'
	# The same start as in internal/sandbox/bwrap.go. Its error says more than a skipped test.
	/usr/bin/bwrap --unshare-all --die-with-parent --new-session --ro-bind / / --proc /proc --dev /dev /usr/bin/true
	;;
*) exit 2 ;;
esac

log=$(mktemp)
status=0
go test -race -count=1 -v ./internal/sandbox >"$log" 2>&1 || status=$?
cat "$log"
test "$status" -eq 0

skipped=$(sed -n 's/^ *--- SKIP: \([^ ]*\) .*/\1/p' "$log" | LC_ALL=C sort | tr '\n' ' ')
rm "$log"
if [ "${skipped% }" != "$expected" ]; then
	echo "skipped: ${skipped% }" >&2
	echo "expected: $expected" >&2
	exit 1
fi
