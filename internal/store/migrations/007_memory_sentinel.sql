-- Schema 7: a mutant whose test run's process tree outgrew its memory
-- limit is a '<memory>' kill (internal/mutate/memguard.go). SQLite cannot
-- alter a CHECK, so mutant is rebuilt with kill, the one table that
-- references it. The store runs with foreign_keys on, and DROP TABLE is
-- then a DELETE that cascades: kill moves to a copy that references the
-- new mutant before either old table is dropped, and the renames carry the
-- reference over. Ids are kept, so every reference stays valid.
CREATE TABLE mutant_new(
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
  sentinel     TEXT    NOT NULL DEFAULT '' CHECK(sentinel IN ('', '<timeout>', '<memory>', '<build>')),
  narrowed     INTEGER NOT NULL DEFAULT 0 CHECK(narrowed IN (0, 1)),
  carried_from INTEGER,
  nth          INTEGER NOT NULL DEFAULT 0,
  UNIQUE(run_id, func_id, site)
) STRICT;
INSERT INTO mutant_new(id, run_id, func_id, site, line, start_byte, end_byte, op, original, replacement, label, outcome,
                       sentinel, narrowed, carried_from, nth)
  SELECT id, run_id, func_id, site, line, start_byte, end_byte, op, original, replacement, label, outcome,
         sentinel, narrowed, carried_from, nth FROM mutant;
CREATE TABLE kill_new(
  mutant_id INTEGER NOT NULL REFERENCES mutant_new(id) ON DELETE CASCADE,
  test_key  TEXT    NOT NULL,
  PRIMARY KEY(mutant_id, test_key)
) STRICT, WITHOUT ROWID;
INSERT INTO kill_new(mutant_id, test_key) SELECT mutant_id, test_key FROM kill;
DROP TABLE kill;
DROP TABLE mutant;
ALTER TABLE mutant_new RENAME TO mutant;
ALTER TABLE kill_new RENAME TO kill;
CREATE INDEX mutant_func ON mutant(func_id, site);
CREATE INDEX kill_test ON kill(test_key);
