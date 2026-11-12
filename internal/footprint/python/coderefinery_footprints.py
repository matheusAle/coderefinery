"""Per-test lines and arcs from a coverage.py data file, for
`coderefinery test --footprints`.

usage: python -I coderefinery_footprints.py DATA_FILE BASE_DIR OUT_JSON

Reads the contexts pytest-cov's --cov-context=test recorded
("<nodeid>|setup", "|run", "|teardown"), merges the phases per node id, drops
the import-time context "", and writes {"helper": 1, "reader": ..., "schema":
..., "tests": {nodeid: {file: {"lines": [...], "arcs": [[from, to], ...]}}}}
with file paths relative to BASE_DIR (files outside it are dropped). A file
whose lines or arcs only the setup or teardown phase executed (fixtures, never
the test's own body) also lists them as "setup_lines" / "setup_arcs". Raw arcs
are written as recorded; coderefinery keeps only those in the `coverage json`
branch universe. Readers, in order: "sqlite" (the documented SQLite schema,
version 7, read with sqlite3), then "api" (the public CoverageData API). When
neither works it writes {"helper": 1, "reader": "none", "error": "<why>",
"tests": {}} and coderefinery falls back to the per-line contexts of
`coverage json --show-contexts`. CODEREFINERY_FOOTPRINT_READER=sqlite|api|json
(a test and debug knob) forces one reader; json skips both.

Loaded as a pytest plugin instead (-p coderefinery_footprints, a wrapped
measure call), it does the same at pytest_unconfigure, after pytest-cov has
saved the data file: DATA_FILE is $COVERAGE_FILE, BASE_DIR the directory
pytest was invoked from, OUT_JSON $CODEREFINERY_CONTEXTS. Without that
variable the plugin does nothing.
Standard library only (plus coverage itself on the api reader).
"""

import json
import os
import sqlite3
import sys

SCHEMA = 7
PHASES = ("|setup", "|run", "|teardown")


def node_id(label):
    for phase in PHASES:
        if label.endswith(phase):
            return label[: -len(phase)]
    return label


def in_setup(label):
    """Whether the context is a fixture phase (setup or teardown), not the
    test's own body (a label without a phase counts as the body)."""
    return label.endswith("|setup") or label.endswith("|teardown")


def relative(path, base):
    if not os.path.isabs(path):
        path = os.path.join(base, path)
    # files of other projects of the repo come back as ../core/src/x.py: the
    # reader decides what lies inside the repo
    return os.path.relpath(os.path.realpath(path), base).replace(os.sep, "/")


def numbits_lines(blob):
    lines = []
    for i, byte in enumerate(blob):
        for bit in range(8):
            if byte & (1 << bit):
                lines.append(i * 8 + bit)
    return lines


class Collector:
    def __init__(self, base):
        self.base = base
        self.tests = {}
        self.paths = {}

    def entry(self, label, path):
        test = node_id(label)
        if not test:
            return None
        if path not in self.paths:
            self.paths[path] = relative(path, self.base)
        rel = self.paths[path]
        if rel is None:
            return None
        return self.tests.setdefault(test, {}).setdefault(
            rel, {"lines": set(), "arcs": set(), "run_lines": set(), "run_arcs": set()}
        )

    def add_arc(self, label, path, start, end):
        e = self.entry(label, path)
        if e is None:
            return
        body = not in_setup(label)
        e["arcs"].add((start, end))
        if body:
            e["run_arcs"].add((start, end))
        for line in (start, end):
            if line > 0:
                e["lines"].add(line)
                if body:
                    e["run_lines"].add(line)

    def add_lines(self, label, path, lines):
        if not lines:
            return
        e = self.entry(label, path)
        if e is not None:
            e["lines"].update(lines)
            if not in_setup(label):
                e["run_lines"].update(lines)

    def result(self):
        out = {}
        for test, files in self.tests.items():
            out[test] = {}
            for f, e in files.items():
                doc = {"lines": sorted(e["lines"]), "arcs": sorted([list(a) for a in e["arcs"]])}
                setup_lines, setup_arcs = e["lines"] - e["run_lines"], e["arcs"] - e["run_arcs"]
                if setup_lines:
                    doc["setup_lines"] = sorted(setup_lines)
                if setup_arcs:
                    doc["setup_arcs"] = sorted([list(a) for a in setup_arcs])
                out[test][f] = doc
        return out


class SchemaError(Exception):
    pass


def schema_version(con):
    return con.execute("select version from coverage_schema").fetchone()[0]


def read_sqlite(data_file, collector):
    con = sqlite3.connect("file:%s?mode=ro" % data_file, uri=True)
    try:
        version = schema_version(con)
        if version != SCHEMA:
            raise SchemaError("schema version %s, not %d" % (version, SCHEMA))
        files = dict(con.execute("select id, path from file"))
        contexts = dict(con.execute("select id, context from context"))
        row = con.execute("select value from meta where key = 'has_arcs'").fetchone()
        if row is not None and int(row[0]):
            for file_id, context_id, start, end in con.execute("select file_id, context_id, fromno, tono from arc"):
                collector.add_arc(contexts[context_id], files[file_id], start, end)
        else:
            for file_id, context_id, blob in con.execute("select file_id, context_id, numbits from line_bits"):
                collector.add_lines(contexts[context_id], files[file_id], numbits_lines(blob))
    finally:
        con.close()


def read_api(data_file, collector):
    import coverage

    if not os.path.isfile(data_file):
        raise FileNotFoundError(data_file)
    data = coverage.CoverageData(basename=data_file)
    data.read()
    for label in sorted(data.measured_contexts()):
        if not node_id(label):
            continue
        data.set_query_context(label)
        for path in data.measured_files():
            arcs = data.arcs(path) if data.has_arcs() else None
            if arcs:
                for start, end in arcs:
                    collector.add_arc(label, path, start, end)
            else:
                collector.add_lines(label, path, data.lines(path) or [])


def stored_schema(data_file):
    try:
        con = sqlite3.connect("file:%s?mode=ro" % data_file, uri=True)
        try:
            return schema_version(con)
        finally:
            con.close()
    except sqlite3.Error:
        return None


READERS = (("sqlite", read_sqlite), ("api", read_api))
KNOB = "CODEREFINERY_FOOTPRINT_READER"


def read(data_file, base, forced):
    """The first reader that works; reader "none" with every reader's
    failure when none does."""
    if forced not in ("", "sqlite", "api", "json"):
        return {"helper": 1, "reader": "none", "error": "%s=%s is not sqlite, api or json" % (KNOB, forced), "tests": {}}
    failures = []
    for name, reader in READERS:
        if forced and forced != name:
            continue
        collector = Collector(base)
        try:
            reader(data_file, collector)
        except Exception as e:  # an unknown schema, a missing or changed API: the next reader
            failures.append("%s reader: %s: %s" % (name, type(e).__name__, " ".join(str(e).split())))
            continue
        return {"helper": 1, "reader": name, "schema": stored_schema(data_file), "tests": collector.result()}
    if forced == "json":
        failures.append("%s=json" % KNOB)
    return {"helper": 1, "reader": "none", "error": "; ".join(failures), "tests": {}}


def write(data_file, base, out):
    doc = read(data_file, os.path.realpath(base), os.environ.get(KNOB, ""))
    os.makedirs(os.path.dirname(os.path.abspath(out)), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(doc, f, sort_keys=True)


def main(argv):
    if len(argv) != 4:
        sys.stderr.write(__doc__.split("\n\n")[1] + "\n")
        return 2
    write(argv[1], argv[2], argv[3])
    return 0


def pytest_unconfigure(config):
    out = os.environ.get("CODEREFINERY_CONTEXTS")
    if not out or hasattr(config, "workerinput"):  # pytest-xdist workers: the controller combines
        return
    data_file = os.path.abspath(os.environ.get("COVERAGE_FILE") or ".coverage")
    write(data_file, str(config.invocation_params.dir), out)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
