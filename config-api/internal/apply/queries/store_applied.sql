-- Each waiting revision up to the oldest one that a registered server uses. Without a server, there is no such revision.
-- The list of config-read starts with the newest applied revision. So these two cases must wait, or the list would no longer name
-- a revision that a server still needs there:
-- 1. A server uses a newer revision without a result, or any server uses a failed one.
-- 2. An earlier revision is refused and has no result.
WITH registered AS (
    SELECT coalesce(s.current_revision, 0) AS current_revision, s.refused FROM server AS s WHERE s.removed_at IS NULL
), oldest AS (
    SELECT min(r.current_revision) AS number FROM registered AS r
), refused AS (
    SELECT f.revision_number FROM refusal AS f
    UNION
    -- A report can arrive after the refusals of this round were stored.
    SELECT (e.item ->> 'revision')::bigint FROM registered AS r CROSS JOIN LATERAL jsonb_array_elements(r.refused) AS e (item)
)
INSERT INTO apply_result (revision_number, result)
SELECT p.revision_number, 'applied'
FROM publication AS p
INNER JOIN oldest AS o ON p.revision_number <= o.number
WHERE NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = p.revision_number)
    AND NOT EXISTS (
        SELECT FROM registered AS r
        LEFT JOIN apply_result AS a ON a.revision_number = r.current_revision
        WHERE a.result = 'failed' OR (r.current_revision > o.number AND a.result IS NULL)
    )
    AND NOT EXISTS (
        SELECT FROM refused AS f
        WHERE f.revision_number <= o.number
            AND NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = f.revision_number)
    )
ORDER BY p.revision_number
ON CONFLICT DO NOTHING
RETURNING revision_number;
