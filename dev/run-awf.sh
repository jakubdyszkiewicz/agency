#!/bin/sh
set -eu
/src/dev/build-awf.sh
exec /state/bin/awf serve
