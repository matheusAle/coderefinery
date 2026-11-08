import pytest

from web.app import App


# Every request test gets an app built by this fixture: App.__init__,
# debug_flag and App.route run in each test's setup, never in its body
# (docs/benchmarks.md 2026-11-07, flask's app fixtures).
@pytest.fixture
def app():
    a = App({"DEBUG": "1"})
    a.route("/", lambda: 200)
    return a
