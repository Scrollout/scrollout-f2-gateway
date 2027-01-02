-- Stores a newer report, and keeps its transaction open until late_report.sql waits for the row. The lock says that the row has changed.
UPDATE server SET report_number = 3000 WHERE name = 'server-a';
SELECT pg_advisory_xact_lock(1000);
DO $$
BEGIN
    FOR _ IN 1..1000 LOOP
        EXIT WHEN EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)));
        PERFORM pg_sleep(0.01);
    END LOOP;
    ASSERT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)));
END
$$;
