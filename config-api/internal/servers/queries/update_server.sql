-- One conditional write: of two reports that replace the same one, only the first finds its row. A removed server registers again.
UPDATE server SET
    report_number = greatest((extract(EPOCH FROM clock_timestamp()) * 1000000)::bigint, report_number + 1),
    reported_at = clock_timestamp(),
    registered_at = CASE WHEN removed_at IS NULL THEN registered_at ELSE clock_timestamp() END,
    removed_at = NULL,
    has_mark = @has_mark,
    current_revision = @current_revision::bigint,
    refused = @refused::jsonb,
    removed_revisions = @removed_revisions::jsonb
WHERE name = @name AND report_number = @replaced
RETURNING report_number;
