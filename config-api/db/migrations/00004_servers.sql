-- +goose Up

-- Each mail server that was ever known, with its last report. Nobody deletes a row: a late first report would otherwise register a
-- removed server again.
CREATE TABLE server (
    -- The name of the Kubernetes node.
    name text PRIMARY KEY,
    -- Microseconds of the database clock, or the last number of this server plus 1. Also a removal gets one.
    report_number bigint NOT NULL CHECK (report_number > 0),
    reported_at timestamptz NOT NULL,
    registered_at timestamptz NOT NULL,
    -- Null for a registered server.
    removed_at timestamptz,
    -- The server has the mark of its registration on its disk.
    has_mark boolean NOT NULL,
    -- Null while the server has no settings that it can use.
    current_revision bigint REFERENCES publication (revision_number),
    -- Both lists have the form of ServerReport in contracts/server-reports.tsp.
    refused jsonb NOT NULL CHECK (jsonb_typeof(refused) = 'array'),
    removed_revisions jsonb NOT NULL CHECK (jsonb_typeof(removed_revisions) = 'array')
);

-- Registrations and removals. The table only grows.
CREATE TABLE server_audit_entry (
    number bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_type text NOT NULL CHECK (event_type IN ('serverRegistered', 'serverRemoved')),
    server_name text NOT NULL REFERENCES server (name),
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    source_address inet NOT NULL,
    -- An entry exists only together with the stored event.
    outcome text NOT NULL CHECK (outcome = 'success'),
    -- Who removed the server, as in change_record. Null for a registration.
    actor_issuer text,
    actor_subject text,
    actor_name text
);

-- Several servers can refuse one revision. A refusal from before this migration names no server.
ALTER TABLE refusal ADD COLUMN server_name text REFERENCES server (name);
ALTER TABLE refusal DROP CONSTRAINT refusal_pkey;
ALTER TABLE refusal ADD CONSTRAINT refusal_once UNIQUE NULLS NOT DISTINCT (revision_number, server_name);

-- The rules of 00002_rights.sql. The database clock sets the time of an audit entry. config-write sets the times of a server from it.
GRANT SELECT ON server, server_audit_entry TO "config-read";

GRANT SELECT, INSERT ON server TO "config-write";
GRANT UPDATE (
    report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) ON server TO "config-write";
GRANT INSERT (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) ON server_audit_entry TO "config-write";
GRANT SELECT (revision_number) ON publication, refusal TO "config-write";

GRANT SELECT ON server TO "config-worker";
GRANT INSERT (server_name) ON refusal TO "config-worker";

ALTER TABLE server ENABLE ROW LEVEL SECURITY;
ALTER TABLE server_audit_entry ENABLE ROW LEVEL SECURITY;

CREATE POLICY read_all ON server FOR SELECT TO "config-read", "config-write", "config-worker" USING (true);
CREATE POLICY read_all ON server_audit_entry FOR SELECT TO "config-read" USING (true);
CREATE POLICY read_numbers ON publication FOR SELECT TO "config-write" USING (true);
CREATE POLICY read_numbers ON refusal FOR SELECT TO "config-write" USING (true);

CREATE POLICY each_new_server ON server FOR INSERT TO "config-write" WITH CHECK (true);

-- A rule on a table cannot read the same table, so this function reads it with the rights of the owner.
-- It is VOLATILE: a report that waited for the row must see the number that another report stored in the meantime.
CREATE FUNCTION stored_report_number(known_name text) RETURNS bigint
LANGUAGE sql VOLATILE SECURITY DEFINER
SET search_path = pg_catalog, public
RETURN (SELECT report_number FROM public.server WHERE name = known_name);

REVOKE ALL ON FUNCTION stored_report_number(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION stored_report_number(text) TO "config-write";

CREATE POLICY only_a_higher_report_number ON server FOR UPDATE TO "config-write"
USING (true)
WITH CHECK (report_number > stored_report_number(name));

-- A removal needs a removed server and a complete actor. A registration needs a registered server and no actor.
CREATE POLICY only_as_the_server_is ON server_audit_entry FOR INSERT TO "config-write"
WITH CHECK (
    EXISTS (
        SELECT FROM server AS s
        WHERE s.name = server_audit_entry.server_name
            AND (s.removed_at IS NULL) = (server_audit_entry.event_type = 'serverRegistered')
    )
    AND num_nonnulls(actor_issuer, actor_subject, actor_name) = CASE event_type WHEN 'serverRemoved' THEN 3 ELSE 0 END
);
