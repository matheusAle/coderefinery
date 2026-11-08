-- Schema 3: the coderefinery version that wrote each history line
-- (docs/design-cli.md §4.1 "tool"), so `history --json` returns the line
-- as written and a trend can tell a tool upgrade from a code change.
-- Lines written before schema 3 have no tool: ''.
ALTER TABLE history ADD COLUMN tool TEXT NOT NULL DEFAULT '';
