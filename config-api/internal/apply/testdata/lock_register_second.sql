-- Waits until config-worker stops at the row of lock_hold_result.sql. The transaction with this row also holds lock 100.
DO $$
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS waiting
        INNER JOIN pg_locks AS held ON held.pid = ANY(pg_blocking_pids(waiting.pid))
        WHERE NOT waiting.granted AND held.locktype = 'advisory' AND held.objid = 100 AND held.granted
            AND held.database = (SELECT d.oid FROM pg_database AS d WHERE d.datname = current_database())
    ) LOOP
        ASSERT clock_timestamp() < now() + interval '4 seconds', 'config-worker does not store the result of 200';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;

-- Server b registers with the older revision 100, in one transaction with the lock, as config-write does.
-- It gets its mark, and takes mail, only if no newer revision is applied.
SELECT pg_advisory_xact_lock(2);
INSERT INTO server (
    name, report_number, reported_at, registered_at, removed_at, has_mark, current_revision, refused, removed_revisions
)
SELECT 'b', 1, clock_timestamp(), clock_timestamp(), NULL, max(a.revision_number) <= 100, 100, '[]'::jsonb, '[]'::jsonb
FROM apply_result AS a
WHERE a.result = 'applied';
