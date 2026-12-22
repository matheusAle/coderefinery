-- Schema 9: a coverage row whose executable lines come from coderefinery's
-- own parser (measure.FillUnloaded: a source file the suite's tool never
-- loaded) is marked, so a reader never ORs them with a tool's: a file
-- version's executable lines are the tools' when any suite's tool reported
-- it, the parser's only when none did (docs/design-monorepo.md §13.4).
ALTER TABLE cov ADD COLUMN parsed INTEGER NOT NULL DEFAULT 0 CHECK(parsed IN (0, 1));
-- Rows stored before: a line-granularity row with no hit and no unit in a
-- run that notes the parser's files, when the run's tool reports units
-- (another row of the run is not 'line'), is one of the parser's.
UPDATE cov SET parsed = 1
 WHERE granularity = 'line' AND hit = x'' AND units = x''
   AND run_id IN (SELECT id FROM run WHERE note LIKE '%the tool never loaded: executable lines from our parser%')
   AND EXISTS (SELECT 1 FROM cov o WHERE o.run_id = cov.run_id AND o.granularity <> 'line');
