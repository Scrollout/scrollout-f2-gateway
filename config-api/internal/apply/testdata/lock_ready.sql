-- Waits until the other transaction of the test has done its first steps. It then holds lock 100, which only the test uses.
DO $$
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS l
        WHERE l.locktype = 'advisory' AND l.objid = 100 AND l.granted
            AND l.database = (SELECT d.oid FROM pg_database AS d WHERE d.datname = current_database())
    ) LOOP
        ASSERT clock_timestamp() < now() + interval '4 seconds', 'the other transaction of the test is not ready';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
