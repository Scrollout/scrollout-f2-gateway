-- The part of config-worker: it holds the lock for the results until a report waits for it, and then stores a result.
SELECT pg_advisory_xact_lock(2);
DO $$
DECLARE
    limit_time CONSTANT timestamptz := clock_timestamp() + INTERVAL '10 seconds';
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS l INNER JOIN pg_database AS d ON d.oid = l.database
        WHERE d.datname = current_database() AND l.locktype = 'advisory' AND l.classid = 0 AND l.objid = 2 AND NOT l.granted
    ) LOOP
        ASSERT clock_timestamp() < limit_time, 'no report waits for the lock';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
INSERT INTO apply_result (revision_number, result) VALUES (400, 'applied');
