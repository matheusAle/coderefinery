-- Schema 8: every function assay scored, not only the offenders the crap
-- findings hold (docs/design-cli.md §2.6 stats): the function count and the
-- CRAP maximum of a snapshot read from the store. coverage and crap are NULL
-- where the function's coverage was not judged (CRAP N/A). assay replaces
-- the rows of the files it analyzed, as it replaces its findings.
CREATE TABLE crap_row(
  snapshot_id INTEGER NOT NULL REFERENCES snapshot(id) ON DELETE CASCADE,
  path        TEXT    NOT NULL,
  ns          TEXT    NOT NULL,
  name        TEXT    NOT NULL,
  start_line  INTEGER NOT NULL,
  end_line    INTEGER NOT NULL,
  cc          INTEGER NOT NULL,
  coverage    REAL,
  crap        REAL,
  kind        TEXT    NOT NULL DEFAULT '',
  PRIMARY KEY(snapshot_id, path, ns, name)
) STRICT, WITHOUT ROWID;
