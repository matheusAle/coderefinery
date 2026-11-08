#!/bin/sh
# fake.sh <set> <tool> <variant>: stands in for upstream / coderefinery in the
# oracle's smoke tests. Copies the canned .metrics files of outputs/<set>/<tool>/<variant>.
set -e
src="$(dirname "$0")/outputs/$1/$2/$3"
mkdir -p .metrics
cp -R "$src/." .metrics/
