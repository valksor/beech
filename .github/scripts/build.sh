#!/bin/sh
# Builds the programs from a copy, because the source is read-only in the container. The argument is the version.
set -eu

cp -R /src "$HOME/beech"
cd "$HOME/beech"
scripts/build.sh "$1"
"dist/beech-linux-$(go env GOARCH)" version
