-- config-write registers a mail server. It keeps its lock until config-worker has waited for it and stopped, or for 10 s.
SELECT pg_advisory_xact_lock(2);
DO $$
DECLARE
    waited boolean := false;
    waits boolean;
BEGIN
    FOR _ IN 1..1000 LOOP
        waits := EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)));
        EXIT WHEN waited AND NOT waits;
        waited := waited OR waits;
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;
