"""Direct targets of each test, for `coderefinery test --footprints`.

A pytest plugin (loaded with -p, from PYTHONPATH; the project is never
edited). While a test's call phase runs, a sys.setprofile hook records each
Python function called from the test's own body. Frames of helpers defined
in the test's file are transparent, so a call made through such a helper
also counts. Fixtures (setup) are not the body. Each process writes
CODEREFINERY_TARGETS_DIR/targets-<pid>.json: {nodeid: [[file, firstlineno,
name], ...]} with absolute file paths. Standard library only.
"""

import inspect
import json
import os
import sys

import pytest

_CALLS = {}


def _body_code(item):
    fn = getattr(item, "obj", None)
    fn = getattr(fn, "__func__", fn)
    try:
        fn = inspect.unwrap(fn)
    except Exception:
        pass
    return getattr(fn, "__code__", None)


@pytest.hookimpl(hookwrapper=True)
def pytest_runtest_call(item):
    code = _body_code(item)
    if code is None:
        yield
        return
    test_file = code.co_filename
    found = set()

    def profile(frame, event, arg):
        if event != "call":
            return
        callee = frame.f_code
        if callee.co_filename == test_file:
            return
        parent = frame.f_back
        while parent is not None and parent.f_code is not code and parent.f_code.co_filename == test_file:
            parent = parent.f_back
        if parent is not None and parent.f_code is code:
            found.add((callee.co_filename, callee.co_firstlineno, callee.co_name))

    previous = sys.getprofile()
    sys.setprofile(profile)
    try:
        yield
    finally:
        sys.setprofile(previous)
        _CALLS.setdefault(item.nodeid, set()).update(found)


def pytest_sessionfinish(session):
    out = os.environ.get("CODEREFINERY_TARGETS_DIR")
    if not out:
        return
    os.makedirs(out, exist_ok=True)
    data = {nodeid: sorted([list(c) for c in calls]) for nodeid, calls in _CALLS.items()}
    path = os.path.join(out, "targets-%d.json" % os.getpid())
    with open(path, "w", encoding="utf-8") as f:
        json.dump(data, f, sort_keys=True)
