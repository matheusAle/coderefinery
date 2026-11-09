-- Schema 4: each mutant's place among its form's sites with the same
-- mutation (op, original, replacement) in source order, 1-based, as
-- mutate saw every site of the file (findings.MutantKey's n is nth - 1).
-- A run that stores only some sites (impact mode, --lines) cannot number
-- them from its own rows. Rows written before schema 4 have none: 0, and
-- refine numbers them from the stored rows as before.
ALTER TABLE mutant ADD COLUMN nth INTEGER NOT NULL DEFAULT 0;
