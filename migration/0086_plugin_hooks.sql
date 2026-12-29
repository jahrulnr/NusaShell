-- The content digest a plugin's hooks were allowed for (#510, ADR-0023 §9):
-- sha256 over the package's files as the owner saw them, without .git and
-- __pycache__. An empty string means the owner allowed no hooks for this
-- plugin; a digest that no longer matches the files on disk
-- means the answer is stale until the owner reads the commands again.
ALTER TABLE plugins ADD COLUMN hooks_approved TEXT NOT NULL DEFAULT '';
