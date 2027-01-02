-- Revision 100 is applied. Revision 200 is published and waits for its result.
-- Server a uses 200, and it is the only registered server.
INSERT INTO revision (number, base_number, content) VALUES (100, NULL, '[]'), (200, 100, '[]');
INSERT INTO publication (revision_number) VALUES (100), (200);
INSERT INTO apply_result (revision_number, result) VALUES (100, 'applied');
UPDATE current_publication SET number = 200;
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
) VALUES ('a', 1, clock_timestamp(), clock_timestamp(), NULL, true, 200, '[]', '[]');
