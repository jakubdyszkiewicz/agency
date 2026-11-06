#!/bin/sh
set -eu
/src/dev/build-awf.sh
exec /state/bin/awf serve --addr 0.0.0.0:8080 --db /state/awf/awf.db
