-- Each attempt runs alone after state.sql and servers.sql. A number is the error code that PostgreSQL must give (42501: no right).
-- "SELECT *" needs the right for each column, and nothing reads the columns.
-- An allowed read must see each row of these files, because a table without a matching rule shows none.
-- A complete row in count() needs the right for each column too.

-- attempt: config-read | allowed | reads revision
DO $$ BEGIN ASSERT (SELECT count(r) = 5 FROM revision AS r); END $$;

-- attempt: config-read | allowed | reads change_record
DO $$ BEGIN ASSERT (SELECT count(r) = 5 FROM change_record AS r); END $$;

-- attempt: config-read | allowed | reads publication
DO $$ BEGIN ASSERT (SELECT count(r) = 4 FROM publication AS r); END $$;

-- attempt: config-read | allowed | reads refusal
DO $$ BEGIN ASSERT (SELECT count(r) = 2 FROM refusal AS r); END $$;

-- attempt: config-read | allowed | reads apply_result
DO $$ BEGIN ASSERT (SELECT count(r) = 2 FROM apply_result AS r); END $$;

-- attempt: config-read | allowed | reads current_publication
DO $$ BEGIN ASSERT (SELECT count(r) = 1 FROM current_publication AS r); END $$;

-- attempt: config-write | allowed | reads revisions
DO $$ BEGIN ASSERT (SELECT count((number, base_number, content)) = 5 FROM revision); END $$;

-- attempt: config-write | allowed | reads the columns for the tag
DO $$ BEGIN ASSERT (SELECT count((revision_number, domain, changed_at)) = 5 FROM change_record); END $$;

-- attempt: config-write | allowed | reads results
DO $$ BEGIN ASSERT (SELECT count((revision_number, result)) = 2 FROM apply_result); END $$;

-- attempt: config-write | allowed | adds a revision with its change record
INSERT INTO revision (number, base_number, content) VALUES (600, 500, '[]');
INSERT INTO change_record (revision_number, actor_issuer, actor_subject, actor_name, domain, action, new_values)
VALUES (600, 'i', 's', 'n', 'b.example', 'add', '{}') RETURNING changed_at;

-- attempt: config-worker | allowed | reads the numbers of revisions
DO $$ BEGIN ASSERT (SELECT count((number, base_number)) = 5 FROM revision); END $$;

-- attempt: config-worker | allowed | reads publication
DO $$ BEGIN ASSERT (SELECT count(r) = 4 FROM publication AS r); END $$;

-- attempt: config-worker | allowed | reads refusal
DO $$ BEGIN ASSERT (SELECT count(r) = 2 FROM refusal AS r); END $$;

-- attempt: config-worker | allowed | reads apply_result
DO $$ BEGIN ASSERT (SELECT count(r) = 2 FROM apply_result AS r); END $$;

-- attempt: config-worker | allowed | reads current_publication
DO $$ BEGIN ASSERT (SELECT count(r) = 1 FROM current_publication AS r); END $$;

-- attempt: config-worker | allowed | publishes and raises the number
INSERT INTO publication (revision_number) VALUES (500);
UPDATE current_publication SET number = 500;

-- attempt: config-worker | allowed | refuses a published revision
INSERT INTO refusal (revision_number, reason) VALUES (400, 'x');

-- attempt: config-worker | allowed | stores applied
INSERT INTO apply_result (revision_number, result) VALUES (400, 'applied');

-- attempt: config-worker | allowed | stores failed after a refusal
INSERT INTO apply_result (revision_number, result) VALUES (300, 'failed');

-- attempt: config-read | 42501 | deletes from revision
DELETE FROM revision;

-- attempt: config-read | 42501 | empties revision
TRUNCATE revision CASCADE;

-- attempt: config-write | 42501 | deletes from revision
DELETE FROM revision;

-- attempt: config-write | 42501 | empties revision
TRUNCATE revision CASCADE;

-- attempt: config-worker | 42501 | deletes from revision
DELETE FROM revision;

-- attempt: config-worker | 42501 | empties revision
TRUNCATE revision CASCADE;

-- attempt: config-read | 42501 | deletes from change_record
DELETE FROM change_record;

-- attempt: config-read | 42501 | empties change_record
TRUNCATE change_record CASCADE;

-- attempt: config-write | 42501 | deletes from change_record
DELETE FROM change_record;

-- attempt: config-write | 42501 | empties change_record
TRUNCATE change_record CASCADE;

-- attempt: config-worker | 42501 | deletes from change_record
DELETE FROM change_record;

-- attempt: config-worker | 42501 | empties change_record
TRUNCATE change_record CASCADE;

-- attempt: config-read | 42501 | deletes from publication
DELETE FROM publication;

-- attempt: config-read | 42501 | empties publication
TRUNCATE publication CASCADE;

-- attempt: config-write | 42501 | deletes from publication
DELETE FROM publication;

-- attempt: config-write | 42501 | empties publication
TRUNCATE publication CASCADE;

-- attempt: config-worker | 42501 | deletes from publication
DELETE FROM publication;

-- attempt: config-worker | 42501 | empties publication
TRUNCATE publication CASCADE;

-- attempt: config-read | 42501 | deletes from refusal
DELETE FROM refusal;

-- attempt: config-read | 42501 | empties refusal
TRUNCATE refusal CASCADE;

-- attempt: config-write | 42501 | deletes from refusal
DELETE FROM refusal;

-- attempt: config-write | 42501 | empties refusal
TRUNCATE refusal CASCADE;

-- attempt: config-worker | 42501 | deletes from refusal
DELETE FROM refusal;

-- attempt: config-worker | 42501 | empties refusal
TRUNCATE refusal CASCADE;

-- attempt: config-read | 42501 | deletes from apply_result
DELETE FROM apply_result;

-- attempt: config-read | 42501 | empties apply_result
TRUNCATE apply_result CASCADE;

-- attempt: config-write | 42501 | deletes from apply_result
DELETE FROM apply_result;

-- attempt: config-write | 42501 | empties apply_result
TRUNCATE apply_result CASCADE;

-- attempt: config-worker | 42501 | deletes from apply_result
DELETE FROM apply_result;

-- attempt: config-worker | 42501 | empties apply_result
TRUNCATE apply_result CASCADE;

-- attempt: config-read | 42501 | deletes from current_publication
DELETE FROM current_publication;

-- attempt: config-read | 42501 | empties current_publication
TRUNCATE current_publication CASCADE;

-- attempt: config-write | 42501 | deletes from current_publication
DELETE FROM current_publication;

-- attempt: config-write | 42501 | empties current_publication
TRUNCATE current_publication CASCADE;

-- attempt: config-worker | 42501 | deletes from current_publication
DELETE FROM current_publication;

-- attempt: config-worker | 42501 | empties current_publication
TRUNCATE current_publication CASCADE;

-- attempt: config-read | 42501 | changes revision
UPDATE revision SET content = '[1]';

-- attempt: config-write | 42501 | changes revision
UPDATE revision SET content = '[1]';

-- attempt: config-worker | 42501 | changes revision
UPDATE revision SET content = '[1]';

-- attempt: config-read | 42501 | changes change_record
UPDATE change_record SET actor_name = 'x';

-- attempt: config-write | 42501 | changes change_record
UPDATE change_record SET actor_name = 'x';

-- attempt: config-worker | 42501 | changes change_record
UPDATE change_record SET actor_name = 'x';

-- attempt: config-read | 42501 | changes publication
UPDATE publication SET revision_number = 1;

-- attempt: config-write | 42501 | changes publication
UPDATE publication SET revision_number = 1;

-- attempt: config-worker | 42501 | changes publication
UPDATE publication SET revision_number = 1;

-- attempt: config-read | 42501 | changes refusal
UPDATE refusal SET reason = 'x';

-- attempt: config-write | 42501 | changes refusal
UPDATE refusal SET reason = 'x';

-- attempt: config-worker | 42501 | changes refusal
UPDATE refusal SET reason = 'x';

-- attempt: config-read | 42501 | changes apply_result
UPDATE apply_result SET result = 'applied';

-- attempt: config-write | 42501 | changes apply_result
UPDATE apply_result SET result = 'applied';

-- attempt: config-worker | 42501 | changes apply_result
UPDATE apply_result SET result = 'applied';

-- attempt: config-read | 42501 | changes current_publication
UPDATE current_publication SET number = 100;

-- attempt: config-write | 42501 | changes current_publication
UPDATE current_publication SET number = 100;

-- attempt: config-read | 42501 | adds a revision
INSERT INTO revision (number, base_number, content) VALUES (600, 500, '[]');

-- attempt: config-worker | 42501 | adds a revision
INSERT INTO revision (number, base_number, content) VALUES (600, 500, '[]');

-- attempt: config-read | 42501 | adds a change record
INSERT INTO change_record (revision_number, actor_issuer, actor_subject, actor_name, domain, action, new_values)
VALUES (500, 'i', 's', 'n', 'b.example', 'add', '{}');

-- attempt: config-worker | 42501 | adds a change record
INSERT INTO change_record (revision_number, actor_issuer, actor_subject, actor_name, domain, action, new_values)
VALUES (500, 'i', 's', 'n', 'b.example', 'add', '{}');

-- attempt: config-write | 42501 | reads who made a change
SELECT actor_name FROM change_record;

-- attempt: config-write | 42501 | reads values of a change
SELECT new_values FROM change_record;

-- attempt: config-write | 42501 | reads the time of a result
SELECT finished_at FROM apply_result;

-- attempt: config-write | 42501 | reads publication
SELECT * FROM publication; -- noqa: AM04

-- attempt: config-write | 42501 | reads refusal
SELECT * FROM refusal; -- noqa: AM04

-- attempt: config-write | 42501 | reads current_publication
SELECT * FROM current_publication; -- noqa: AM04

-- attempt: config-write | 42501 | sets the time of a change
INSERT INTO revision (number, base_number, content) VALUES (600, 500, '[]');
INSERT INTO change_record (
    revision_number, changed_at, actor_issuer, actor_subject, actor_name, domain, action, new_values
) VALUES (600, now(), 'i', 's', 'n', 'b.example', 'add', '{}');

-- attempt: config-write | 42501 | adds a revision with a lower number
INSERT INTO revision (number, base_number, content) VALUES (450, 500, '[]');

-- attempt: config-write | 42501 | adds a change record for an old revision
INSERT INTO revision (number, base_number, content) VALUES (600, 500, '[]');
INSERT INTO change_record (revision_number, actor_issuer, actor_subject, actor_name, domain, action, new_values)
VALUES (500, 'i', 's', 'n', 'b.example', 'add', '{}');

-- attempt: config-write | 42501 | adds a second change record for an old revision
INSERT INTO change_record (revision_number, actor_issuer, actor_subject, actor_name, domain, action, new_values)
VALUES (400, 'i', 's', 'n', 'b.example', 'add', '{}');

-- attempt: config-read | 42501 | publishes
INSERT INTO publication (revision_number) VALUES (500);

-- attempt: config-read | 42501 | stores a refusal
INSERT INTO refusal (revision_number, reason) VALUES (400, 'x');

-- attempt: config-read | 42501 | stores a result
INSERT INTO apply_result (revision_number, result) VALUES (400, 'applied');

-- attempt: config-read | 42501 | adds a current number
INSERT INTO current_publication (single, number) VALUES (true, 100);

-- attempt: config-write | 42501 | publishes
INSERT INTO publication (revision_number) VALUES (500);

-- attempt: config-write | 42501 | stores a refusal
INSERT INTO refusal (revision_number, reason) VALUES (400, 'x');

-- attempt: config-write | 42501 | stores a result
INSERT INTO apply_result (revision_number, result) VALUES (400, 'applied');

-- attempt: config-write | 42501 | adds a current number
INSERT INTO current_publication (single, number) VALUES (true, 100);

-- attempt: config-worker | 42501 | reads the content of a revision
SELECT content FROM revision;

-- attempt: config-worker | 42501 | reads change records
SELECT revision_number FROM change_record;

-- attempt: config-worker | 42501 | calls the function of config-write
SELECT newest_revision();

-- attempt: config-worker | 42501 | publishes a failed revision
INSERT INTO publication (revision_number) VALUES (200);

-- attempt: config-worker | 42501 | stores failed without a refusal
INSERT INTO apply_result (revision_number, result) VALUES (400, 'failed');

-- attempt: config-worker | 42501 | stores applied for a refused revision
INSERT INTO apply_result (revision_number, result) VALUES (300, 'applied');

-- attempt: config-worker | 42501 | stores a result before the publication
INSERT INTO apply_result (revision_number, result) VALUES (500, 'applied');

-- attempt: config-worker | 42501 | refuses a revision before its publication
INSERT INTO refusal (revision_number, reason) VALUES (500, 'x');

-- attempt: config-worker | 42501 | refuses an applied revision
INSERT INTO refusal (revision_number, reason) VALUES (100, 'x');

-- attempt: config-worker | 42501 | raises the number to a revision that is not published
UPDATE current_publication SET number = 500;

-- attempt: config-worker | 42501 | adds a second current number
INSERT INTO current_publication (single, number) VALUES (true, 100);

-- attempt: config-worker | 42501 | sets the time in publication
INSERT INTO publication (revision_number, published_at) VALUES (500, now());

-- attempt: config-worker | 42501 | sets the time in refusal
INSERT INTO refusal (revision_number, reason, refused_at) VALUES (400, 'x', now());

-- attempt: config-worker | 42501 | sets the time in apply_result
INSERT INTO apply_result (revision_number, result, finished_at) VALUES (400, 'applied', now());

-- attempt: config-read | 42501 | creates a table
CREATE TABLE x (y int);

-- attempt: config-read | 42501 | reads the list of migrations
SELECT * FROM goose_db_version; -- noqa: AM04

-- attempt: config-read | 42501 | switches a rule off
ALTER TABLE revision DISABLE ROW LEVEL SECURITY;

-- attempt: config-read | 42501 | becomes the owner
SET ROLE "config-migrate";

-- attempt: config-write | 42501 | creates a table
CREATE TABLE x (y int);

-- attempt: config-write | 42501 | reads the list of migrations
SELECT * FROM goose_db_version; -- noqa: AM04

-- attempt: config-write | 42501 | switches a rule off
ALTER TABLE revision DISABLE ROW LEVEL SECURITY;

-- attempt: config-write | 42501 | becomes the owner
SET ROLE "config-migrate";

-- attempt: config-worker | 42501 | creates a table
CREATE TABLE x (y int);

-- attempt: config-worker | 42501 | reads the list of migrations
SELECT * FROM goose_db_version; -- noqa: AM04

-- attempt: config-worker | 42501 | switches a rule off
ALTER TABLE revision DISABLE ROW LEVEL SECURITY;

-- attempt: config-worker | 42501 | becomes the owner
SET ROLE "config-migrate";

-- attempt: config-read | allowed | reads server
DO $$ BEGIN ASSERT (SELECT count(r) = 3 FROM server AS r); END $$;

-- attempt: config-write | allowed | reads server
DO $$ BEGIN ASSERT (SELECT count(r) = 3 FROM server AS r); END $$;

-- attempt: config-worker | allowed | reads server
DO $$ BEGIN ASSERT (SELECT count(r) = 3 FROM server AS r); END $$;

-- attempt: config-read | allowed | reads server_audit_entry
DO $$ BEGIN ASSERT (SELECT count(r) = 2 FROM server_audit_entry AS r); END $$;

-- attempt: config-write | allowed | reads the numbers in publication
DO $$ BEGIN ASSERT (SELECT count(revision_number) = 4 FROM publication); END $$;

-- attempt: config-write | allowed | reads the numbers in refusal
DO $$ BEGIN ASSERT (SELECT count(revision_number) = 2 FROM refusal); END $$;

-- attempt: config-write | allowed | registers a new server with its audit entry
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-d', 1, now(), now(), NULL, false, 400, '[]', '[]');
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-d', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-write | allowed | changes each column of a server except its name
-- The number is lower than the one of server-a, because the rule compares a server only with itself.
UPDATE server SET
    report_number = 11,
    reported_at = now(),
    registered_at = now(),
    removed_at = now(),
    has_mark = true,
    current_revision = 400,
    refused = '[{"revision": 300, "reason": "x"}]',
    removed_revisions = '[300]'
WHERE name = 'server-b';
DO $$ BEGIN ASSERT (
    SELECT report_number = 11 AND has_mark AND current_revision = 400 AND removed_at IS NOT NULL FROM server WHERE name = 'server-b'
); END $$;

-- attempt: config-write | allowed | removes a server with its audit entry
UPDATE server SET report_number = 1001, removed_at = now() WHERE name = 'server-a';
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-a', '192.0.2.1', 'success', 'i', 's', 'n');

-- attempt: config-write | allowed | registers a removed server again with its audit entry
UPDATE server SET report_number = 501, registered_at = now(), removed_at = NULL WHERE name = 'server-c';
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-c', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-worker | allowed | stores the refusals of one revision by two servers
INSERT INTO refusal (revision_number, server_name, reason) VALUES (400, 'server-a', 'x'), (400, 'server-b', 'x');

-- attempt: config-worker | allowed | adds the refusal of a server to one without a server
INSERT INTO refusal (revision_number, server_name, reason) VALUES (300, 'server-a', 'x');

-- attempt: config-worker | 23505 | stores a refusal of one server twice
INSERT INTO refusal (revision_number, server_name, reason) VALUES (400, 'server-a', 'x'), (400, 'server-a', 'y');

-- attempt: config-worker | 23505 | stores a refusal without a server twice
INSERT INTO refusal (revision_number, reason) VALUES (400, 'x'), (400, 'y');

-- attempt: config-worker | 23503 | stores a refusal of an unknown server
INSERT INTO refusal (revision_number, server_name, reason) VALUES (400, 'server-x', 'x');

-- attempt: config-write | 23503 | stores a server with a revision that is not published
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-d', 1, now(), now(), NULL, false, 500, '[]', '[]');

-- attempt: config-write | 23505 | adds a known server again
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-c', 1, now(), now(), NULL, false, 400, '[]', '[]');

-- attempt: config-read | 42501 | deletes from server
DELETE FROM server;

-- attempt: config-read | 42501 | empties server
TRUNCATE server CASCADE;

-- attempt: config-write | 42501 | deletes from server
DELETE FROM server;

-- attempt: config-write | 42501 | empties server
TRUNCATE server CASCADE;

-- attempt: config-worker | 42501 | deletes from server
DELETE FROM server;

-- attempt: config-worker | 42501 | empties server
TRUNCATE server CASCADE;

-- attempt: config-read | 42501 | deletes from server_audit_entry
DELETE FROM server_audit_entry;

-- attempt: config-read | 42501 | empties server_audit_entry
TRUNCATE server_audit_entry CASCADE;

-- attempt: config-write | 42501 | deletes from server_audit_entry
DELETE FROM server_audit_entry;

-- attempt: config-write | 42501 | empties server_audit_entry
TRUNCATE server_audit_entry CASCADE;

-- attempt: config-worker | 42501 | deletes from server_audit_entry
DELETE FROM server_audit_entry;

-- attempt: config-worker | 42501 | empties server_audit_entry
TRUNCATE server_audit_entry CASCADE;

-- attempt: config-read | 42501 | adds a server
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-d', 1, now(), now(), NULL, false, 400, '[]', '[]');

-- attempt: config-read | 42501 | changes a server
UPDATE server SET report_number = 1001 WHERE name = 'server-a';

-- attempt: config-read | 42501 | adds an audit entry of a server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-a', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-worker | 42501 | adds a server
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('server-d', 1, now(), now(), NULL, false, 400, '[]', '[]');

-- attempt: config-worker | 42501 | changes a server
UPDATE server SET report_number = 1001 WHERE name = 'server-a';

-- attempt: config-worker | 42501 | adds an audit entry of a server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-a', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-read | 42501 | changes server_audit_entry
UPDATE server_audit_entry SET outcome = 'x';

-- attempt: config-write | 42501 | changes server_audit_entry
UPDATE server_audit_entry SET outcome = 'x';

-- attempt: config-worker | 42501 | changes server_audit_entry
UPDATE server_audit_entry SET outcome = 'x';

-- attempt: config-write | 42501 | reads server_audit_entry
SELECT number FROM server_audit_entry;

-- attempt: config-worker | 42501 | reads server_audit_entry
SELECT number FROM server_audit_entry;

-- attempt: config-write | 42501 | changes the name of a server
UPDATE server SET report_number = 1001, name = 'server-d' WHERE name = 'server-a';

-- attempt: config-write | 42501 | reads the time of a publication
SELECT published_at FROM publication;

-- attempt: config-write | 42501 | reads the server of a refusal
SELECT server_name FROM refusal;

-- attempt: config-write | 42501 | reads the reason of a refusal
SELECT reason FROM refusal;

-- attempt: config-write | 42501 | reads the time of a refusal
SELECT refused_at FROM refusal;

-- attempt: config-read | 42501 | changes the server of a refusal
UPDATE refusal SET server_name = 'server-a';

-- attempt: config-write | 42501 | changes the server of a refusal
UPDATE refusal SET server_name = 'server-a';

-- attempt: config-worker | 42501 | changes the server of a refusal
UPDATE refusal SET server_name = 'server-a';

-- attempt: config-read | 42501 | stores the refusal of a server
INSERT INTO refusal (revision_number, server_name, reason) VALUES (400, 'server-a', 'x');

-- attempt: config-write | 42501 | stores the refusal of a server
INSERT INTO refusal (revision_number, server_name, reason) VALUES (400, 'server-a', 'x');

-- attempt: config-write | 42501 | stores a report with a lower number
UPDATE server SET report_number = 999 WHERE name = 'server-a';

-- attempt: config-write | 42501 | stores a report with the same number
UPDATE server SET report_number = 1000, has_mark = false WHERE name = 'server-a';

-- attempt: config-write | 42501 | changes a server without a new number
UPDATE server SET has_mark = false WHERE name = 'server-a';

-- attempt: config-write | 42501 | removes a server without a new number
UPDATE server SET removed_at = now() WHERE name = 'server-a';

-- attempt: config-write | 42501 | sets the time of an audit entry of a server
INSERT INTO server_audit_entry (event_type, server_name, occurred_at, source_address, outcome)
VALUES ('serverRegistered', 'server-a', now(), '192.0.2.1', 'success');

-- attempt: config-write | 42501 | sets the number of an audit entry of a server
INSERT INTO server_audit_entry (number, event_type, server_name, source_address, outcome)
OVERRIDING SYSTEM VALUE
VALUES (1000, 'serverRegistered', 'server-a', '192.0.2.1', 'success');

-- attempt: config-write | 42501 | adds the removal of a registered server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-a', '192.0.2.1', 'success', 'i', 's', 'n');

-- attempt: config-write | 42501 | adds the registration of a removed server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-c', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-write | 42501 | adds the removal of an unknown server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-x', '192.0.2.1', 'success', 'i', 's', 'n');

-- attempt: config-write | 42501 | adds the registration of an unknown server
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-x', '192.0.2.1', 'success', NULL, NULL, NULL);

-- attempt: config-write | 42501 | adds a removal without the issuer of its actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-c', '192.0.2.1', 'success', NULL, 's', 'n');

-- attempt: config-write | 42501 | adds a registration with the issuer of an actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-a', '192.0.2.1', 'success', 'i', NULL, NULL);

-- attempt: config-write | 42501 | adds a removal without the subject of its actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-c', '192.0.2.1', 'success', 'i', NULL, 'n');

-- attempt: config-write | 42501 | adds a registration with the subject of an actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-a', '192.0.2.1', 'success', NULL, 's', NULL);

-- attempt: config-write | 42501 | adds a removal without the name of its actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRemoved', 'server-c', '192.0.2.1', 'success', 'i', 's', NULL);

-- attempt: config-write | 42501 | adds a registration with the name of an actor
INSERT INTO server_audit_entry (
    event_type, server_name, source_address, outcome, actor_issuer, actor_subject, actor_name
) VALUES ('serverRegistered', 'server-a', '192.0.2.1', 'success', NULL, NULL, 'n');
