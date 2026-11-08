"""Impact selection for `coderefinery measure --base` (a pytest plugin).

Loaded with -p from PYTHONPATH (the project is never edited). Collection
stays whole, so every module is imported exactly as in a full run (what a
module executes at import time is measured alike); only the selected items
run: CODEREFINERY_SELECT names a JSON file {"ids": [node id, ...],
"files": [test file, ...]}, paths relative to pytest's rootdir. Items
neither named nor in a named file are deselected. Standard library only.
"""

import json
import os


def pytest_collection_modifyitems(session, config, items):
    path = os.environ.get("CODEREFINERY_SELECT")
    if not path:
        return
    with open(path, encoding="utf-8") as f:
        sel = json.load(f)
    ids = set(sel.get("ids") or [])
    files = set(sel.get("files") or [])
    keep, drop = [], []
    for item in items:
        nodeid = item.nodeid
        if nodeid in ids or nodeid.split("[", 1)[0] in ids or nodeid.split("::", 1)[0] in files:
            keep.append(item)
        else:
            drop.append(item)
    if drop:
        config.hook.pytest_deselected(items=drop)
        items[:] = keep
