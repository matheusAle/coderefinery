-- Schema 11: logged errors (docs/design-cli.md §2.4, "Logged errors"). What
-- a results run's passing tests logged, folded per (test, kind, signature):
-- an error, a warning or a swallowed failure; the signature is the message
-- with its numbers, paths, hex and timestamps stripped (internal/logged); a
-- sample as logged (samples capped at 8 KiB per test, past it ''), the
-- source location the output named ('' / 0: none) and how many times. test
-- is the canonical id as the run's test rows hold it, '(suite)' for output
-- no single test owns. Rows hang off the results run, so a carried run
-- carries them; mutants runs never hold any. A results run of producer 1
-- (stored before schema 11) captured nothing: refine does not judge it.
CREATE TABLE log(
  run_id    INTEGER NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  test      TEXT    NOT NULL,
  kind      TEXT    NOT NULL CHECK(kind IN ('error', 'warning', 'swallowed')),
  signature TEXT    NOT NULL,
  sample    TEXT    NOT NULL DEFAULT '',
  file      TEXT    NOT NULL DEFAULT '',
  line      INTEGER NOT NULL DEFAULT 0 CHECK(line >= 0),
  count     INTEGER NOT NULL CHECK(count >= 1),
  PRIMARY KEY(run_id, test, kind, signature)
) STRICT;
