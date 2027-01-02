-- The rule AppliedIsTrue: no server takes mail with a revision that is older than an applied one.
DO $$
BEGIN
    ASSERT (SELECT count(*) = 2 FROM server AS s WHERE s.removed_at IS NULL), 'not both servers are registered';
    ASSERT NOT EXISTS (
        SELECT FROM server AS s
        INNER JOIN apply_result AS a ON a.revision_number > s.current_revision
        WHERE s.has_mark AND a.result = 'applied'
    ), 'false "applied": a server takes mail with an older revision';
END
$$;
