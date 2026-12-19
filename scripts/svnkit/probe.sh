#!/bin/sh
set -eu
cp -R /src/subversion/tests/cmdline /tmp/cmdline
cd /tmp/cmdline
chmod -R u+w .
"$1" -d --foreground -r "$PWD" &
exec python3 basic_tests.py --bin=/bin-jsvn --tools-bin=/bin-svn --parallel-instances=0 --url=svn://127.0.0.1 1:10
