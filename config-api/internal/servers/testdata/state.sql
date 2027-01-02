-- State before each test. The owner of the tables writes it, so no rule applies.
-- 100 and 200 applied, 300 refused and failed, 400 published and waiting, 500 only stored.
INSERT INTO revision (number, base_number, content) VALUES
(100, NULL, '[]'), (200, 100, '[]'), (300, 200, '[]'), (400, 200, '[]'), (500, 400, '[]');
INSERT INTO publication (revision_number) VALUES (100), (200), (300), (400);
INSERT INTO refusal (revision_number, reason) VALUES (300, 'invalidContent');
-- The result of 100 comes last. So the newest applied revision is not the one with the last result.
INSERT INTO apply_result (revision_number, result, finished_at) VALUES
(300, 'failed', now() - INTERVAL '2 minutes'), (200, 'applied', now() - INTERVAL '2 minutes'), (100, 'applied', now());

-- What the steps of steps.sql compare with the table of the servers.
CREATE TABLE remembered (servers jsonb NOT NULL);
CREATE TABLE wanted (reports jsonb NOT NULL);
