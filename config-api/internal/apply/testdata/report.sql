-- The last report of a mail server, as config-write stores it. It also registers the server. The owner of the tables writes it, so no rule applies.
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES (
    @name, 1, clock_timestamp(), clock_timestamp(), NULL, true, nullif(@current::bigint, 0), @refused::jsonb, @removed::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    report_number = server.report_number + 1,
    reported_at = excluded.reported_at,
    removed_at = NULL,
    current_revision = excluded.current_revision,
    refused = excluded.refused,
    removed_revisions = excluded.removed_revisions;
