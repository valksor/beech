#!/bin/sh
# Checks the code, the scripts, the workflows and the changelog. "go run" checks each tool against the checksum database
# of Go. CHANGELOG_SINCE is the commit before a push. It can be empty by mistake, and then the check must fail.
set -eux

unformatted=$(gofmt -l .)
test -z "$unformatted"
go vet ./...
go mod tidy -diff
go run ./internal/tools/changelog check ${CHANGELOG_SINCE+"$CHANGELOG_SINCE"}
shellcheck scripts/*.sh .github/scripts/*.sh
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 run ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
