-- The result of 200 points to this row. So config-worker stops after it read the servers, and before the end of its transaction.
SELECT r.number FROM revision AS r WHERE r.number = 200 FOR UPDATE;
SELECT pg_advisory_xact_lock(100);

-- config-worker continues only when the registration waits for the lock. Without a lock, the registration ends before.
DO $$
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS l
        WHERE l.locktype = 'advisory' AND l.objid = 2 AND NOT l.granted
            AND l.database = (SELECT d.oid FROM pg_database AS d WHERE d.datname = current_database())
    ) AND NOT EXISTS (SELECT FROM server AS s WHERE s.name = 'b') LOOP
        ASSERT clock_timestamp() < now() + interval '4 seconds', 'the registration neither waits for the lock nor ends';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
