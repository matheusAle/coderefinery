-- Schema 2: what a test executed only while its fixtures ran (pytest setup
-- and teardown), per footprint (docs/design-cli.md §6, the flask noise
-- class). lines and units stay the union of every phase (mutants on setup
-- lines are killed by the test, and narrowing needs them); setup_lines and
-- setup_units are the subset no run phase executed, so refine can tell a
-- function the test body reaches from one only its fixtures reach.
-- Collectors without phases leave both empty.
ALTER TABLE footprint ADD COLUMN setup_lines BLOB NOT NULL DEFAULT x'';
ALTER TABLE footprint ADD COLUMN setup_units BLOB NOT NULL DEFAULT x'';
