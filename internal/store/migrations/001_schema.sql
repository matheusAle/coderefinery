-- coderefinery store, schema v1 (docs/design-cli.md §3.4; internal/store/README.md).
-- Every regular table is STRICT. Times are RFC 3339 UTC text. Bitset BLOBs are
-- little-endian, bit k = line k or unit ordinal k, trailing zero bytes trimmed.

CREATE TABLE meta(
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
) STRICT;

-- One state of the code: a commit plus the working tree ('' commit outside git).
CREATE TABLE snapshot(
  id         INTEGER PRIMARY KEY,
  commit_sha TEXT    NOT NULL,
  tree_hash  TEXT    NOT NULL,
  dirty      INTEGER NOT NULL DEFAULT 0 CHECK(dirty IN (0, 1)),
  tool       TEXT    NOT NULL,
  created    TEXT    NOT NULL,
  complete   INTEGER NOT NULL DEFAULT 0 CHECK(complete IN (0, 1)),
  UNIQUE(commit_sha, tree_hash)
) STRICT;

CREATE TABLE module(
  id   INTEGER PRIMARY KEY,
  dir  TEXT NOT NULL,
  lang TEXT NOT NULL,
  tool TEXT NOT NULL DEFAULT '',
  UNIQUE(dir, lang)
) STRICT;

-- One layer measured for one module. Reused while its key matches.
CREATE TABLE run(
  id         INTEGER PRIMARY KEY,
  module_id  INTEGER NOT NULL REFERENCES module(id) ON DELETE CASCADE,
  layer      TEXT    NOT NULL CHECK(layer IN ('results', 'coverage', 'footprints', 'mutants', 'renders')),
  input_hash TEXT    NOT NULL,
  producer   INTEGER NOT NULL,
  options    TEXT    NOT NULL DEFAULT '{}' CHECK(json_valid(options)),
  tool       TEXT    NOT NULL,
  status     TEXT    NOT NULL DEFAULT 'ok' CHECK(status IN ('ok', 'failed', 'error')),
  note       TEXT    NOT NULL DEFAULT '',
  seconds    REAL    NOT NULL DEFAULT 0,
  created    TEXT    NOT NULL,
  complete   INTEGER NOT NULL DEFAULT 0 CHECK(complete IN (0, 1)),
  UNIQUE(module_id, layer, input_hash, producer, options)
) STRICT;

CREATE TABLE snapshot_run(
  snapshot_id INTEGER NOT NULL REFERENCES snapshot(id) ON DELETE CASCADE,
  run_id      INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  carried     INTEGER NOT NULL DEFAULT 0 CHECK(carried IN (0, 1)),
  PRIMARY KEY(snapshot_id, run_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX snapshot_run_run ON snapshot_run(run_id);

CREATE TABLE file(
  id   INTEGER PRIMARY KEY,
  path TEXT NOT NULL UNIQUE
) STRICT;

-- A file at one content (git blob sha). Functions and units hang off it.
CREATE TABLE file_version(
  id      INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES file(id) ON DELETE CASCADE,
  blob    TEXT    NOT NULL,
  lines   INTEGER NOT NULL,
  UNIQUE(file_id, blob)
) STRICT;

CREATE TABLE func(
  id         INTEGER PRIMARY KEY,
  fv_id      INTEGER NOT NULL REFERENCES file_version(id) ON DELETE CASCADE,
  ns         TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  form       TEXT    NOT NULL DEFAULT '',
  start_line INTEGER NOT NULL,
  end_line   INTEGER NOT NULL,
  start_byte INTEGER NOT NULL DEFAULT -1,
  end_byte   INTEGER NOT NULL DEFAULT -1,
  cc         INTEGER NOT NULL,
  digest     TEXT    NOT NULL DEFAULT '',
  UNIQUE(fv_id, ns, name, start_line)
) STRICT;

-- changed line -> enclosing function: dimension 1 = file version, 2 = lines.
CREATE VIRTUAL TABLE func_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi);
CREATE TRIGGER func_span_ins AFTER INSERT ON func BEGIN
  INSERT INTO func_span VALUES (new.id, new.fv_id, new.fv_id, new.start_line, max(new.start_line, new.end_line));
END;
CREATE TRIGGER func_span_del AFTER DELETE ON func BEGIN
  DELETE FROM func_span WHERE id = old.id;
END;

-- One measurable arm, block, region or probe; ord is its bit in unit bitsets
-- (append-only per file version), uid the collector's id (footprint.Unit.ID).
CREATE TABLE unit(
  id       INTEGER PRIMARY KEY,
  fv_id    INTEGER NOT NULL REFERENCES file_version(id) ON DELETE CASCADE,
  ord      INTEGER NOT NULL,
  uid      TEXT    NOT NULL,
  kind     TEXT    NOT NULL,
  line     INTEGER NOT NULL,
  col      INTEGER NOT NULL DEFAULT 0,
  end_line INTEGER NOT NULL DEFAULT 0,
  end_col  INTEGER NOT NULL DEFAULT 0,
  to_line  INTEGER NOT NULL DEFAULT 0,
  arm      INTEGER NOT NULL DEFAULT 0,
  arms     INTEGER NOT NULL DEFAULT 0,
  type     TEXT    NOT NULL DEFAULT '',
  UNIQUE(fv_id, ord),
  UNIQUE(fv_id, uid)
) STRICT;

CREATE VIRTUAL TABLE unit_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi);
CREATE TRIGGER unit_span_ins AFTER INSERT ON unit BEGIN
  INSERT INTO unit_span VALUES (new.id, new.fv_id, new.fv_id, new.line, max(new.line, new.end_line));
END;
CREATE TRIGGER unit_span_del AFTER DELETE ON unit BEGIN
  DELETE FROM unit_span WHERE id = old.id;
END;

-- One test case of a results or footprints run (internal/testresult.Case).
CREATE TABLE test(
  id       INTEGER PRIMARY KEY,
  run_id   INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  key      TEXT    NOT NULL,
  locator  TEXT    NOT NULL DEFAULT '',
  file     TEXT    NOT NULL DEFAULT '',
  suite    TEXT    NOT NULL DEFAULT '[]' CHECK(json_valid(suite)),
  name     TEXT    NOT NULL DEFAULT '',
  base     TEXT    NOT NULL DEFAULT '',
  parent   INTEGER NOT NULL DEFAULT 0 CHECK(parent IN (0, 1)),
  status   TEXT    NOT NULL CHECK(status IN ('pass', 'fail', 'skip', 'error')),
  duration REAL    NOT NULL DEFAULT 0,
  flaky    INTEGER NOT NULL DEFAULT 0 CHECK(flaky IN (0, 1)),
  failure  TEXT    NOT NULL DEFAULT '',
  UNIQUE(run_id, key)
) STRICT;
CREATE INDEX test_key ON test(key);

-- Coverage of one file version in one coverage run: line bitsets, and the
-- unit universe this tool reports plus the units taken.
CREATE TABLE cov(
  run_id      INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  fv_id       INTEGER NOT NULL REFERENCES file_version(id),
  granularity TEXT    NOT NULL DEFAULT 'line'
              CHECK(granularity IN ('branch', 'block', 'region', 'probe', 'branch-count', 'line')),
  exec        BLOB    NOT NULL,
  hit         BLOB    NOT NULL,
  units       BLOB    NOT NULL DEFAULT x'',
  taken       BLOB    NOT NULL DEFAULT x'',
  PRIMARY KEY(run_id, fv_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX cov_fv ON cov(fv_id);

-- JaCoCo method counters (instructions); Cloverage forms alike.
CREATE TABLE cov_method(
  run_id  INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  fv_id   INTEGER NOT NULL REFERENCES file_version(id),
  name    TEXT    NOT NULL DEFAULT '',
  line    INTEGER NOT NULL,
  covered INTEGER NOT NULL,
  missed  INTEGER NOT NULL
) STRICT;
CREATE INDEX cov_method_run ON cov_method(run_id, fv_id);

-- What one test executed in one file version.
CREATE TABLE footprint(
  test_id INTEGER NOT NULL REFERENCES test(id) ON DELETE CASCADE,
  fv_id   INTEGER NOT NULL REFERENCES file_version(id),
  lines   BLOB    NOT NULL,
  units   BLOB    NOT NULL DEFAULT x'',
  PRIMARY KEY(test_id, fv_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX footprint_fv ON footprint(fv_id);

-- A test's direct targets; line 0 names the whole file, func_id is set once resolved.
CREATE TABLE target(
  test_id INTEGER NOT NULL REFERENCES test(id) ON DELETE CASCADE,
  fv_id   INTEGER NOT NULL REFERENCES file_version(id),
  line    INTEGER NOT NULL DEFAULT 0,
  name    TEXT    NOT NULL DEFAULT '',
  func_id INTEGER REFERENCES func(id),
  PRIMARY KEY(test_id, fv_id, line)
) STRICT, WITHOUT ROWID;
CREATE INDEX target_func ON target(func_id);

CREATE TABLE mutant(
  id           INTEGER PRIMARY KEY,
  run_id       INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  func_id      INTEGER NOT NULL REFERENCES func(id),
  site         TEXT    NOT NULL,
  line         INTEGER NOT NULL,
  start_byte   INTEGER NOT NULL,
  end_byte     INTEGER NOT NULL,
  op           TEXT    NOT NULL,
  original     TEXT    NOT NULL,
  replacement  TEXT    NOT NULL,
  label        TEXT    NOT NULL DEFAULT '',
  outcome      TEXT    NOT NULL CHECK(outcome IN ('killed', 'survived', 'uncovered')),
  sentinel     TEXT    NOT NULL DEFAULT '' CHECK(sentinel IN ('', '<timeout>', '<build>')),
  narrowed     INTEGER NOT NULL DEFAULT 0 CHECK(narrowed IN (0, 1)),
  carried_from INTEGER,
  UNIQUE(run_id, func_id, site)
) STRICT;
CREATE INDEX mutant_func ON mutant(func_id, site);

-- Kill matrix, joined on the canonical test id (a mutants run is carried
-- independently of the results run whose test rows it would otherwise name).
CREATE TABLE kill(
  mutant_id INTEGER NOT NULL REFERENCES mutant(id) ON DELETE CASCADE,
  test_key  TEXT    NOT NULL,
  PRIMARY KEY(mutant_id, test_key)
) STRICT, WITHOUT ROWID;
CREATE INDEX kill_test ON kill(test_key);

CREATE TABLE render(
  run_id    INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  path      TEXT    NOT NULL,
  ns        TEXT    NOT NULL DEFAULT '',
  component TEXT    NOT NULL,
  renders   INTEGER NOT NULL,
  mounts    INTEGER NOT NULL,
  updates   INTEGER NOT NULL,
  total_ms  REAL    NOT NULL,
  max_ms    REAL    NOT NULL,
  PRIMARY KEY(run_id, path, component)
) STRICT, WITHOUT ROWID;

-- assay and refine output per snapshot (internal/findings.Finding).
CREATE TABLE finding(
  id          INTEGER PRIMARY KEY,
  snapshot_id INTEGER NOT NULL REFERENCES snapshot(id) ON DELETE CASCADE,
  layer       TEXT    NOT NULL CHECK(layer IN ('assay', 'refine')),
  kind        TEXT    NOT NULL,
  key         TEXT    NOT NULL,
  short       TEXT    NOT NULL,
  severity    TEXT    NOT NULL CHECK(severity IN ('gate', 'advice')),
  file        TEXT    NOT NULL DEFAULT '',
  line        INTEGER NOT NULL DEFAULT 0,
  value       REAL    NOT NULL DEFAULT 0,
  threshold   REAL    NOT NULL DEFAULT 0,
  over        INTEGER NOT NULL DEFAULT 0 CHECK(over IN (0, 1)),
  detail      TEXT    CHECK(detail IS NULL OR json_valid(detail)),
  UNIQUE(snapshot_id, key)
) STRICT;
CREATE INDEX finding_kind_key ON finding(kind, key);
CREATE INDEX finding_short ON finding(short);

CREATE TABLE not_judged(
  snapshot_id INTEGER NOT NULL REFERENCES snapshot(id) ON DELETE CASCADE,
  layer       TEXT    NOT NULL CHECK(layer IN ('assay', 'refine')),
  section     TEXT    NOT NULL,
  reason      TEXT    NOT NULL,
  PRIMARY KEY(snapshot_id, section)
) STRICT, WITHOUT ROWID;

-- Index of .coderefinery/decisions/*.jsonl (the text is the truth).
CREATE TABLE decision(
  seq        INTEGER PRIMARY KEY,
  key        TEXT    NOT NULL,
  verdict    TEXT    NOT NULL CHECK(verdict IN ('accept', 'revoke')),
  who        TEXT    NOT NULL DEFAULT '',
  why        TEXT    NOT NULL,
  at         TEXT    NOT NULL,
  expires    TEXT,
  commit_sha TEXT    NOT NULL DEFAULT '',
  src        TEXT    NOT NULL,
  line       INTEGER NOT NULL,
  UNIQUE(src, line)
) STRICT;
CREATE INDEX decision_key ON decision(key, at);

-- Index of .coderefinery/history/*.jsonl (the text is the truth).
CREATE TABLE history(
  seq        INTEGER PRIMARY KEY,
  at         TEXT    NOT NULL,
  commit_sha TEXT    NOT NULL DEFAULT '',
  tree_hash  TEXT    NOT NULL DEFAULT '',
  branch     TEXT    NOT NULL DEFAULT '',
  event      TEXT    NOT NULL,
  layers     TEXT    NOT NULL DEFAULT '[]' CHECK(json_valid(layers)),
  totals     TEXT    NOT NULL DEFAULT '{}' CHECK(json_valid(totals)),
  src        TEXT    NOT NULL,
  line       INTEGER NOT NULL,
  UNIQUE(src, line)
) STRICT;
CREATE INDEX history_at ON history(at);
CREATE INDEX history_crap_over ON history(json_extract(totals, '$.crap_over'));
CREATE INDEX history_dup_pairs ON history(json_extract(totals, '$.dup_pairs'));
CREATE INDEX history_score ON history(json_extract(totals, '$.score'));
CREATE INDEX history_survived ON history(json_extract(totals, '$.survived'));
CREATE INDEX history_suite_s ON history(json_extract(totals, '$.suite_s'));

-- What of each text file is imported: size and sha256 of its complete lines.
CREATE TABLE text_import(
  path   TEXT    PRIMARY KEY,
  size   INTEGER NOT NULL,
  sha256 TEXT    NOT NULL,
  lines  INTEGER NOT NULL
) STRICT;

-- Full-text search over test ids, finding keys and decision whys
-- (trigram: any substring of 3+ characters). search_doc is the content
-- table; triggers keep both in step with test, finding and decision rows.
CREATE TABLE search_doc(
  id   INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK(kind IN ('test', 'finding', 'decision')),
  key  TEXT NOT NULL,
  text TEXT NOT NULL,
  UNIQUE(kind, key)
) STRICT;
CREATE VIRTUAL TABLE search USING fts5(key, text, content='search_doc', content_rowid='id', tokenize='trigram');
CREATE TRIGGER search_doc_ins AFTER INSERT ON search_doc BEGIN
  INSERT INTO search(rowid, key, text) VALUES (new.id, new.key, new.text);
END;
CREATE TRIGGER search_doc_del AFTER DELETE ON search_doc BEGIN
  INSERT INTO search(search, rowid, key, text) VALUES ('delete', old.id, old.key, old.text);
END;
CREATE TRIGGER search_doc_upd AFTER UPDATE ON search_doc BEGIN
  INSERT INTO search(search, rowid, key, text) VALUES ('delete', old.id, old.key, old.text);
  INSERT INTO search(rowid, key, text) VALUES (new.id, new.key, new.text);
END;
CREATE TRIGGER test_search AFTER INSERT ON test BEGIN
  INSERT OR IGNORE INTO search_doc(kind, key, text) VALUES ('test', new.key, new.key);
END;
CREATE TRIGGER finding_search AFTER INSERT ON finding BEGIN
  INSERT OR IGNORE INTO search_doc(kind, key, text) VALUES ('finding', new.key, new.key || ' ' || new.file);
END;
CREATE TRIGGER decision_search AFTER INSERT ON decision BEGIN
  INSERT INTO search_doc(kind, key, text) VALUES ('decision', new.key, new.key || ' ' || new.why)
    ON CONFLICT(kind, key) DO UPDATE SET text = excluded.text;
END;
