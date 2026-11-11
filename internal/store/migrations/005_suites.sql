-- Schema 5: suites (docs/design-monorepo.md §11.1). A run belongs to a
-- (project, suite): the project is its module's dir, the suite a named set
-- of tests one measure call runs. Coverage is repo-wide, so the only
-- per-suite switch is the kind ('' = inferred per file). The suite name and
-- the command's sha256 go into the run's canonical options, so the run
-- key's UNIQUE(module_id, layer, input_hash, producer, options) needs no
-- rebuild. Runs stored before schema 5 have no suite: NULL, read as the
-- suite 'test' of their module.
CREATE TABLE suite(
  id        INTEGER PRIMARY KEY,
  module_id INTEGER NOT NULL REFERENCES module(id) ON DELETE CASCADE,
  name      TEXT NOT NULL,
  runner    TEXT NOT NULL DEFAULT '',
  kind      TEXT NOT NULL DEFAULT '' CHECK(kind IN ('', 'unit', 'integration', 'e2e')),
  UNIQUE(module_id, name)
) STRICT;
ALTER TABLE run ADD COLUMN suite_id INTEGER REFERENCES suite(id);
CREATE INDEX run_suite ON run(suite_id);
