-- Each waiting revision with a refusal. With several servers, it fails at once: the server that refused it can be away for a long time.
-- The only server must first confirm that it removed the revision: otherwise it could use these values again after a restart.
INSERT INTO apply_result (revision_number, result)
SELECT DISTINCT f.revision_number, 'failed'
FROM refusal AS f
WHERE NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = f.revision_number)
    AND (
        (SELECT count(*) FROM server AS s WHERE s.removed_at IS NULL) > 1
        OR EXISTS (SELECT FROM server AS s WHERE s.removed_at IS NULL AND s.removed_revisions @> to_jsonb(f.revision_number))
    )
ORDER BY f.revision_number
ON CONFLICT DO NOTHING
RETURNING revision_number;
