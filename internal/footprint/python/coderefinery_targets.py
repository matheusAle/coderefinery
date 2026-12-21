"""Direct targets of each test, for `coderefinery test --footprints`.

A pytest plugin (loaded with -p, from PYTHONPATH; the project is never
edited). While a test's call phase runs, a sys.setprofile hook records each
Python function called from the test's own body. Frames of helpers defined
in the test's file are transparent, so a call made through such a helper
also counts. Fixtures (setup) are not the body. Each process writes
CODEREFINERY_TARGETS_DIR/targets-<pid>.json: {nodeid: [[file, firstlineno,
name], ...]} with absolute file paths.

A Python child process a test phase starts (subprocess with the inherited
environment) is measured under that phase's context: while the phase runs,
COVERAGE_PROCESS_CONFIG holds the run's coverage config with the context
"<nodeid>|<phase>" and a parallel data file, which coverage's .pth (7.10+)
starts in the child and pytest-cov combines at the end. Standard library
only (plus the coverage that is running).
"""

import contextlib
import copy
import inspect
import json
import os
import sys

import pytest

_CALLS = {}
_CHILD_ENV = "COVERAGE_PROCESS_CONFIG"


def _child_config(context):
    """The run's coverage config for a child process, serialized: under
    context, a parallel data file beside the run's. None when no coverage is
    running or it is older than 7.10 (no serialize, no .pth)."""
    cov_module = sys.modules.get("coverage")
    cov = cov_module.Coverage.current() if cov_module is not None and hasattr(cov_module.Coverage, "current") else None
    if cov is None or not hasattr(cov.config, "serialize"):
        return None
    config = copy.copy(cov.config)
    config.context = context
    config.dynamic_context = None
    config.parallel = True
    config.data_file = os.path.abspath(cov.config.data_file)
    try:
        return config.serialize()
    except Exception:
        return None


@contextlib.contextmanager
def _children_of(item, phase):
    data = _child_config("%s|%s" % (item.nodeid, phase))
    if data is None:
        yield
        return
    previous = os.environ.get(_CHILD_ENV)
    os.environ[_CHILD_ENV] = data
    try:
        yield
    finally:
        if previous is None:
            os.environ.pop(_CHILD_ENV, None)
        else:
            os.environ[_CHILD_ENV] = previous


@pytest.hookimpl(hookwrapper=True)
def pytest_runtest_setup(item):
    with _children_of(item, "setup"):
        yield


@pytest.hookimpl(hookwrapper=True)
def pytest_runtest_teardown(item):
    with _children_of(item, "teardown"):
        yield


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
    with _children_of(item, "run"):
        yield from _record_calls(item)


def _record_calls(item):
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
