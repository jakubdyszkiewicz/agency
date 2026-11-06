#!/bin/sh
set -eu
mkdir -p /state/bin
# Publish atomically so a running agent never sees a partially written binary.
tmp="$(mktemp /state/bin/awf.XXXXXXXX)"
trap 'rm -f "$tmp"' EXIT HUP INT TERM
go build -o "$tmp" ./cmd/awf
chmod 755 "$tmp"
mv -f "$tmp" /state/bin/awf
