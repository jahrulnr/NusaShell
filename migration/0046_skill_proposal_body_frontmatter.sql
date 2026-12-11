-- One historical patch stored its rendered frontmatter inside body as well
-- as in the name and description columns; the current draft rule refuses a
-- body that opens its own frontmatter, so the row failed hydration and the
-- applied-changes list answered 500. Strip the leading block only where it
-- duplicates the row's own name and description byte for byte, together with
-- the blank line the writer left after the closing fence; every other row
-- is untouched.
UPDATE skill_proposals
SET body = substr(body, length(
      '---' || char(10) ||
      'name: ' || name || char(10) ||
      'description: ' || description || char(10) ||
      '---' || char(10) || char(10)) + 1)
WHERE substr(body, 1, length(
      '---' || char(10) ||
      'name: ' || name || char(10) ||
      'description: ' || description || char(10) ||
      '---' || char(10) || char(10)))
    = '---' || char(10) ||
      'name: ' || name || char(10) ||
      'description: ' || description || char(10) ||
      '---' || char(10) || char(10);
