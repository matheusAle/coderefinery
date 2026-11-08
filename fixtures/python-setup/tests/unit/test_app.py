import pytest

from web.app import App, debug_flag


def test_debug_is_on_with_1():
    assert debug_flag({"DEBUG": "1"}) is True


def test_debug_is_off_without_it():
    assert debug_flag({}) is False


def test_an_empty_path_is_refused():
    app = App({})
    app.route("/a", None)
    with pytest.raises(ValueError):
        app.route("", None)
