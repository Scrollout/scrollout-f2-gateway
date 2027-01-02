-- Each waiting revision that a registered server refused in its last report. Each server has its own refusal.
INSERT INTO refusal (revision_number, server_name, reason)
SELECT p.revision_number, s.name, e.item ->> 'reason'
FROM server AS s
CROSS JOIN LATERAL jsonb_array_elements(s.refused) AS e (item)
INNER JOIN publication AS p ON p.revision_number = (e.item ->> 'revision')::bigint
WHERE s.removed_at IS NULL
    AND NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = p.revision_number)
ORDER BY p.revision_number, s.name
ON CONFLICT DO NOTHING;
