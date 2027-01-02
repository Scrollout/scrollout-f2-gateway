-- A refusal counts from its report on, also before config-worker stores it. Without a revision in use, nothing is refused.
SELECT
    (SELECT max(a.revision_number) FROM apply_result AS a WHERE a.result = 'applied') AS newest_applied,
    EXISTS (SELECT FROM refusal AS f WHERE f.revision_number = @current_revision::bigint)
    OR EXISTS (
        SELECT FROM server AS s
        WHERE s.removed_at IS NULL AND s.refused @> jsonb_build_array(jsonb_build_object('revision', @current_revision::bigint))
    ) AS current_refused;
