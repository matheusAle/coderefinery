-- Schema 6: a history line of schema 2 belongs to one (project, suite) and
-- carries that suite's own numbers (docs/design-monorepo.md §11.4). Lines of
-- schema 1 keep the defaults: no project, no suite, no metrics.
ALTER TABLE history ADD COLUMN schema  INTEGER NOT NULL DEFAULT 1;
ALTER TABLE history ADD COLUMN project TEXT    NOT NULL DEFAULT '';
ALTER TABLE history ADD COLUMN suite   TEXT    NOT NULL DEFAULT '';
ALTER TABLE history ADD COLUMN kind    TEXT    NOT NULL DEFAULT '';
ALTER TABLE history ADD COLUMN metrics TEXT    NOT NULL DEFAULT '{}' CHECK(json_valid(metrics));
