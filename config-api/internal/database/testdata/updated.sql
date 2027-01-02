-- Each attempt runs alone on tables that come from the release before the mail servers, with the rows of state.sql, and then get the
-- newer migrations. The form of an attempt is the one of rights.sql.

-- attempt: config-read | allowed | keeps each old refusal without a server
DO $$ BEGIN ASSERT (
    SELECT array_agg(revision_number ORDER BY revision_number) = '{200,300}' FROM refusal
    WHERE server_name IS NULL AND reason = 'invalidContent' AND refused_at IS NOT NULL
); END $$;

-- attempt: config-read | allowed | finds no server and no audit entry
DO $$ BEGIN ASSERT (SELECT count(*) = 0 FROM server) AND (SELECT count(*) = 0 FROM server_audit_entry); END $$;

-- attempt: config-write | allowed | registers the first server
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-d', 1, now(), now(), NULL, false, 400, '[]', '[]');

-- attempt: config-worker | allowed | stores failed after an old refusal
INSERT INTO apply_result (revision_number, result) VALUES (300, 'failed');

-- attempt: config-worker | 23505 | repeats an old refusal without a server
INSERT INTO refusal (revision_number, server_name, reason) VALUES (300, NULL, 'x');
