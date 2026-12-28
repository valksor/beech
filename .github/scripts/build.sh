#!/bin/sh
# Builds the archives from a copy, because the source is read-only in the container, and starts the program of this
# system. The argument is the version.
set -eu

cp -R /src "$HOME/beech"
cd "$HOME/beech"
scripts/build.sh "$1"
mkdir "$HOME/started"
tar -xzf "dist/beech-v$1-linux-$(go env GOARCH).tar.gz" -C "$HOME/started"
"$HOME/started/beech" version
