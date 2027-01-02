-- Each waiting revision that was built from a refused one, directly or through other revisions, for each server that refused this one.
WITH RECURSIVE built_from_refused AS (
    SELECT f.revision_number AS number, f.server_name FROM refusal AS f
    UNION
    SELECT r.number, b.server_name FROM revision AS r INNER JOIN built_from_refused AS b ON r.base_number = b.number
)
INSERT INTO refusal (revision_number, server_name, reason)
SELECT b.number, b.server_name, 'baseRefused'
FROM built_from_refused AS b
INNER JOIN publication AS p ON p.revision_number = b.number
WHERE NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = b.number)
ORDER BY b.number, b.server_name
ON CONFLICT DO NOTHING;
