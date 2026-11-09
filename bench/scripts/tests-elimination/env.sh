# Environment of a test-elimination benchmark run (bench/README.md, "Test elimination";
# docs/benchmarks.md §2.8). Source from any shell: toolchains inside the repo folder, the
# bench-built binary, and the run directory.
#   TESTS_RUN   where a run's outputs go (default .local/bench-tests/runs-final)
export ASDF_PYTHON_VERSION=${ASDF_PYTHON_VERSION:-3.12.3}
export ASDF_JAVA_VERSION=${ASDF_JAVA_VERSION:-temurin-21.0.13+9.0.LTS}
export ASDF_RUST_VERSION=${ASDF_RUST_VERSION:-1.99.1}
_te_root=$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")/../../.." && pwd)
# shellcheck source=/dev/null
source "$_te_root/harness/env.sh"
export BT="$REPO_LOCAL/bench-tests"
export CR="$REPO_LOCAL/bench/bin/coderefinery"   # bench/run.sh build: git archive of HEAD
export TESTS_RUN="${TESTS_RUN:-$BT/runs-final}"
export JAVA_HOME="$HOME/.asdf/installs/java/$ASDF_JAVA_VERSION"
export MAVEN_OPTS="-Dmaven.repo.local=$REPO_LOCAL/m2"
export RUSTUP_HOME="$HOME/.asdf/installs/rust/$ASDF_RUST_VERSION"
export CARGO_HOME="$REPO_LOCAL/cargo-home"
export PATH="$JAVA_HOME/bin:$REPO_LOCAL/tools/maven/bin:$CARGO_HOME/bin:$HOME/.asdf/installs/rust/$ASDF_RUST_VERSION/bin:$PATH"
export GOTMPDIR="$REPO_LOCAL/tmp"
unset _te_root
