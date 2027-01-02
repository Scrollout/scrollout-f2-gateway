-- Server b registers with the older revision 100, in one transaction with the lock, as config-write does.
-- 100 is the newest applied revision, so the server gets its mark and takes mail.
SELECT pg_advisory_xact_lock(2);
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
)
SELECT 'b', 1, clock_timestamp(), clock_timestamp(), NULL, max(a.revision_number) <= 100, 100, '[]'::jsonb, '[]'::jsonb
FROM apply_result AS a
WHERE a.result = 'applied';
SELECT pg_advisory_xact_lock(100);

-- The registration ends only when config-worker waits for the lock. Without a lock, config-worker stores its result before.
DO $$
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS l
        WHERE l.locktype = 'advisory' AND l.objid = 2 AND NOT l.granted
            AND l.database = (SELECT d.oid FROM pg_database AS d WHERE d.datname = current_database())
    ) AND NOT EXISTS (SELECT FROM apply_result AS a WHERE a.revision_number = 200) LOOP
        ASSERT clock_timestamp() < now() + interval '4 seconds', 'config-worker neither waits for the lock nor stores a result';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
