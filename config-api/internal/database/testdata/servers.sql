-- More state before each attempt of rights.sql: the mail servers. It runs after state.sql, which is also the state before migration 00004.
-- server-a is registered and has the highest number, server-b is registered and has no settings, server-c is removed.
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES
('server-a', 1000, now(), now(), NULL, true, 400, '[{"revision": 300, "reason": "invalidContent"}]', '[300]'),
('server-b', 10, now(), now(), NULL, false, NULL, '[]', '[]'),
('server-c', 500, now(), now(), now(), true, 100, '[]', '[]');
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES
('serverRegistered', 'server-a', '192.0.2.1', 'success', NULL, NULL, NULL),
('serverRemoved', 'server-c', '192.0.2.9', 'success', 'issuer', 'subject', 'name');
