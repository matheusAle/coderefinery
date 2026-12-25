"""What tests logged, for `coderefinery measure` (a pytest plugin).

Loaded with -p from PYTHONPATH (the project is never edited). Writes every
warning pytest records to the file CODEREFINERY_LOGS names, one JSON line
each: the test's node id ("" for a warning raised outside a test: while
collecting or configuring), the category, the message and the file and
line it was raised from. Log records, stdout and stderr come through the
JUnit report (junit_logging=all). Standard library only.
"""

import json
import os


def pytest_warning_recorded(warning_message, when, nodeid, location):
    path = os.environ.get("CODEREFINERY_LOGS")
    if not path:
        return
    category = warning_message.category
    record = {
        "nodeid": nodeid if when == "runtest" else "",
        "category": getattr(category, "__name__", str(category)),
        "message": str(warning_message.message),
        "filename": warning_message.filename or "",
        "lineno": warning_message.lineno or 0,
    }
    try:
        with open(path, "a", encoding="utf-8") as f:
            f.write(json.dumps(record) + "\n")
    except OSError:
        pass
