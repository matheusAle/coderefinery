#!/usr/bin/env bash
# (Re)create the dependencies of the test-ingestion fixtures (docs/design-tests.md):
# a second Python venv with pytest-cov (contexts) for fixtures/python-tests and
# fixtures/python-footprints (docs/design-footprints.md) and fixtures/python-setup
# (pytest fixtures: refine's setup-only rule), and
# node_modules for the TS/JS ones (ts-footprints and js-footprints too) and
# fixtures/react (assay --only react, measure --renders). fixtures/rust-footprints (and rust-exec-lines) need
# cargo, cargo-nextest and cargo-llvm-cov on PATH (nothing is installed here).
# The harness fixtures (setup.sh) are untouched.
# Installs stay under .local/ and the fixture dirs; deletes use literal paths only.
set -euo pipefail
source "$(dirname "$0")/../harness/env.sh"
F="$REPO_ROOT/fixtures"
TESTS_VENV="$REPO_LOCAL/venvs/fixture-python-tests"
if [ ! -x "$TESTS_VENV/bin/python" ]; then
  python3 -m venv "$TESTS_VENV"
fi
"$TESTS_VENV/bin/pip" install -q pytest==9.2.0 coverage==7.17.1 pytest-cov==7.0.0
ln -sfn "$TESTS_VENV" "$F/python-tests/.venv"
ln -sfn "$TESTS_VENV" "$F/python-footprints/.venv"
ln -sfn "$TESTS_VENV" "$F/python-setup/.venv"
ln -sfn "$TESTS_VENV" "$F/monorepo-python/.venv"
for d in ts-tests js-jest-tests monorepo-jest monorepo-js react ts-footprints js-footprints; do
  if [ -f "$F/$d/package-lock.json" ]; then (cd "$F/$d" && npm ci --no-audit --no-fund); fi
done
cd "$F" || exit 1
find python-tests -name '*.pyc' -delete
find python-tests -name __pycache__ -type d -empty -delete
rm -rf python-tests/.pytest_cache python-tests/.metrics python-tests/target
find python-footprints -name '*.pyc' -delete
find python-footprints -name __pycache__ -type d -empty -delete
rm -rf python-footprints/.pytest_cache python-footprints/.metrics python-footprints/target
find python-setup -name '*.pyc' -delete
find python-setup -name __pycache__ -type d -empty -delete
rm -rf python-setup/.pytest_cache python-setup/.metrics python-setup/target python-setup/.coderefinery
find monorepo-python -name "*.pyc" -delete
find monorepo-python -name __pycache__ -type d -empty -delete
rm -rf monorepo-python/.pytest_cache monorepo-python/api/.pytest_cache monorepo-python/core/.pytest_cache monorepo-python/.metrics monorepo-python/target monorepo-python/.coverage
rm -rf go-tests/.metrics go-tests/target
rm -rf go-footprints/.metrics go-footprints/target
rm -rf ts-tests/.metrics ts-tests/target ts-tests/coverage ts-tests/node_modules/.vite
rm -rf js-jest-tests/.metrics js-jest-tests/target js-jest-tests/coverage
rm -rf monorepo-jest/.metrics monorepo-jest/target monorepo-jest/coverage
rm -rf monorepo-js/.metrics monorepo-js/target monorepo-js/coverage monorepo-js/apps/web/coverage monorepo-js/packages/core/coverage monorepo-js/node_modules/.vite
rm -rf react/.metrics react/target react/coverage react/node_modules/.vite
rm -rf ts-footprints/.metrics ts-footprints/target ts-footprints/coverage ts-footprints/node_modules/.vite
rm -rf js-footprints/.metrics js-footprints/target js-footprints/coverage
rm -rf rust-footprints/.metrics rust-footprints/target rust-footprints/Cargo.lock
rm -rf monorepo-rust/.metrics monorepo-rust/target monorepo-rust/Cargo.lock
rm -rf rust-exec-lines/.metrics rust-exec-lines/target rust-exec-lines/Cargo.lock
rm -rf monorepo-java/target monorepo-java/core/target monorepo-java/app/target monorepo-java/.metrics monorepo-go/.metrics monorepo-go/cover.out
echo "test fixtures ready"
