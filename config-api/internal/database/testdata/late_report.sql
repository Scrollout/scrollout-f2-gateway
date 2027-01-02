-- Starts while newer_report.sql has not ended, so it still sees the old number 1000. Its own number is between the old and the newer one.
DO $$
BEGIN
    FOR _ IN 1..1000 LOOP
        EXIT WHEN EXISTS (
            SELECT FROM pg_locks AS l INNER JOIN pg_database AS d ON d.oid = l.database
            WHERE l.locktype = 'advisory' AND l.objid = 1000 AND d.datname = current_database()
        );
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
UPDATE server SET report_number = 2000 WHERE name = 'server-a';
