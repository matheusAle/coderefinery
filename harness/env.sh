# Source this file before running anything in this repo.
# Keeps every cache, venv, module and package download inside the repo folder.
REPO_ROOT="${REPO_ROOT:-/Users/matheusale/workspaces/ub-mode}"
export REPO_ROOT
export REPO_LOCAL="$REPO_ROOT/.local"

# Python / pip
export PIP_CACHE_DIR="$REPO_LOCAL/cache/pip"
export PIP_DISABLE_PIP_VERSION_CHECK=1
export PIP_REQUIRE_VIRTUALENV=1          # refuse any pip install outside a venv
export XDG_CACHE_HOME="$REPO_LOCAL/cache/xdg"

# Node / npm
export npm_config_cache="$REPO_LOCAL/cache/npm"
export npm_config_prefix="$REPO_LOCAL/npm-global"
export npm_config_update_notifier=false
export npm_config_fund=false
export npm_config_audit=false
export NO_UPDATE_NOTIFIER=1

# Go
export GOPATH="$REPO_LOCAL/go"
export GOCACHE="$REPO_LOCAL/cache/go-build"
export GOMODCACHE="$REPO_LOCAL/go/pkg/mod"
export GOENV="$REPO_LOCAL/go/env"
export GOTOOLCHAIN=local
export GOFLAGS="-modcacherw"

# Upstream tools and the shared fixture interpreter (pytest + coverage).
export UPSTREAM="$REPO_ROOT/upstream"
export FIXTURE_VENV="$REPO_LOCAL/venvs/fixture-python"
export SCRATCH_ROOT="$REPO_LOCAL/scratch"

# Deterministic, colourless tool output.
export NO_COLOR=1
export FORCE_COLOR=0
export CI=1
export TZ=UTC
export LANG=en_US.UTF-8
export LC_ALL=en_US.UTF-8

# Go from asdf (.tool-versions at the repo root), behind a wrapper that
# points HOME inside the repo for the go process only: Go writes telemetry
# counters to os.UserConfigDir() (~/Library/Application Support/go), which no
# env var redirects. GOPATH/GOCACHE/GOMODCACHE/GOENV above are explicit. The
# tests go runs inherit the fake HOME too, and a rustup proxy (cargo on a CI
# runner) finds its toolchains in $HOME/.rustup unless RUSTUP_HOME says
# where: the wrapper keeps the real home's (asdf's rust sets its own).
REPO_GOROOT_BIN="${REPO_GOROOT_BIN:-$HOME/.asdf/installs/golang/1.26.1/go/bin}"
# The other toolchains are asdf shims too. Tests run fixtures from temp dirs,
# where no .tool-versions applies, so a shim with no selected version exits 126
# and the test skips as if the tool were missing. Pin the versions this repo is
# tested with, unless the caller already chose one.
export ASDF_NODEJS_VERSION="${ASDF_NODEJS_VERSION:-24.13.0}"
export ASDF_PYTHON_VERSION="${ASDF_PYTHON_VERSION:-3.12.3}"
export ASDF_JAVA_VERSION="${ASDF_JAVA_VERSION:-temurin-21.0.13+9.0.LTS}"
export ASDF_RUST_VERSION="${ASDF_RUST_VERSION:-1.99.1}"
mkdir -p "$REPO_LOCAL/bin" "$REPO_LOCAL/home"
if [ ! -x "$REPO_LOCAL/bin/go" ] || ! grep -q "$REPO_GOROOT_BIN" "$REPO_LOCAL/bin/go" || ! grep -q RUSTUP_HOME "$REPO_LOCAL/bin/go"; then
  printf '#!/bin/sh\nexport RUSTUP_HOME="${RUSTUP_HOME:-%s/.rustup}"\nHOME="%s" exec "%s/go" "$@"\n' "$HOME" "$REPO_LOCAL/home" "$REPO_GOROOT_BIN" > "$REPO_LOCAL/bin/go"
  chmod +x "$REPO_LOCAL/bin/go"
fi
# The fixture venv's python3 wins, so crapper's `python3 -m coverage` never touches the system Python.
PATH="$REPO_LOCAL/bin:$FIXTURE_VENV/bin:$REPO_LOCAL/npm-global/bin:$GOPATH/bin:$PATH"
export PATH
mkdir -p "$PIP_CACHE_DIR" "$npm_config_cache" "$GOCACHE" "$GOMODCACHE" "$SCRATCH_ROOT" "$XDG_CACHE_HOME"
