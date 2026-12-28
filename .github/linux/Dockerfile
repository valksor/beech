# What the "linux" job of ci.yml runs in: Go, bwrap for the sandbox, and shellcheck.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50
RUN apt-get update \
	&& apt-get install -y --no-install-recommends bubblewrap shellcheck \
	&& useradd --create-home --uid 4001 tester \
	&& git config --system --add safe.directory /src
# A normal user, because some tests need files that cannot be read, and root reads each one.
USER tester
ENV GOPATH=/home/tester/go GOTOOLCHAIN=local
WORKDIR /src
