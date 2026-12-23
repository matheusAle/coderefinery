-- Schema 10: a test's peak memory, resident bytes of its process tree at
-- its largest, where the runner gives each test a process of its own (Go's
-- go test -exec per-test runs, cargo nextest): the footprints run's test
-- rows hold it, and the mutants engine sizes a narrowed run's memory limit
-- from the peaks of the tests it runs (mutants.limits per-test). 0 = not
-- measured: every row stored before, and every runner that runs its tests
-- in one process.
ALTER TABLE test ADD COLUMN peak INTEGER NOT NULL DEFAULT 0 CHECK(peak >= 0);
