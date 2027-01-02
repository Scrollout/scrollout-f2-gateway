-- A server without a registration has no mark.
INSERT INTO server (
    name, report_number, reported_at, registered_at, has_mark, current_revision, refused, removed_revisions
) VALUES (
    @name, (extract(EPOCH FROM clock_timestamp()) * 1000000)::bigint, clock_timestamp(), clock_timestamp(), false,
    @current_revision::bigint, @refused::jsonb, @removed_revisions::jsonb
)
RETURNING report_number;
