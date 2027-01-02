-- Each step runs alone, with the login of the owner of the tables. A test calls it by its name.

-- step: remember the servers
DELETE FROM remembered;
INSERT INTO remembered (servers)
SELECT coalesce(jsonb_object_agg(s.name, to_jsonb(s) || jsonb_build_object('version', s.xmin::text)), '{}') FROM server AS s;

-- step: no row is different
DO $$
BEGIN
    ASSERT (
        SELECT coalesce(jsonb_object_agg(s.name, to_jsonb(s) || jsonb_build_object('version', s.xmin::text)), '{}') FROM server AS s
    ) = (SELECT servers FROM remembered), 'a row of a server is different';
END
$$;

-- step: compare the reports
DO $$
DECLARE
    want CONSTANT jsonb := (SELECT reports FROM wanted);
    got CONSTANT jsonb := (
        SELECT coalesce(jsonb_object_agg(s.name, jsonb_strip_nulls(jsonb_build_object(
            'registered', s.has_mark, 'current', s.current_revision, 'refused', s.refused, 'removed', s.removed_revisions
        ))), '{}') FROM server AS s
    );
BEGIN
    DELETE FROM wanted;
    IF got IS DISTINCT FROM want THEN
        RAISE EXCEPTION 'stored: %, want: %', got, want;
    END IF;
    ASSERT (SELECT coalesce(bool_and(s.reported_at BETWEEN now() - INTERVAL '1 minute' AND now()), true) FROM server AS s),
    'reported_at is not the time of the report';
END
$$;

-- step: mail-1 has a new report and the old registration
DO $$
BEGIN
    ASSERT (
        SELECT s.reported_at > (r.servers -> s.name ->> 'reported_at')::timestamptz FROM server AS s CROSS JOIN remembered AS r WHERE s.name = 'mail-1'
    ), 'reported_at is the old one';
    ASSERT (
        SELECT s.registered_at = (r.servers -> s.name ->> 'registered_at')::timestamptz FROM server AS s CROSS JOIN remembered AS r WHERE s.name = 'mail-1'
    ), 'registered_at is different';
END
$$;

-- step: mail-1 has a new registration
DO $$
BEGIN
    ASSERT (
        SELECT s.registered_at > (r.servers -> s.name ->> 'registered_at')::timestamptz AND s.registered_at <= now() AND s.removed_at IS NULL
        FROM server AS s CROSS JOIN remembered AS r WHERE s.name = 'mail-1'
    ), 'the registration is the old one';
END
$$;

-- step: remove mail-1
UPDATE server SET
    removed_at = clock_timestamp(),
    report_number = greatest(report_number + 1, (extract(EPOCH FROM clock_timestamp()) * 1000000)::bigint)
WHERE name = 'mail-1';

-- step: the clock goes back
UPDATE server SET report_number = 9000000000000000000;

-- step: no revision has a result
DELETE FROM apply_result;

-- step: publish 10001 revisions
INSERT INTO revision (number, content) SELECT n, '[]' FROM generate_series(1001, 11001) AS g (n);
INSERT INTO publication (revision_number) SELECT n FROM generate_series(1001, 11001) AS g (n);

-- step: config-write cannot read the results
REVOKE SELECT ON apply_result FROM "config-write";

-- step: wait until the lock is held
DO $$
DECLARE
    limit_time CONSTANT timestamptz := clock_timestamp() + INTERVAL '10 seconds';
BEGIN
    WHILE NOT EXISTS (
        SELECT FROM pg_locks AS l INNER JOIN pg_database AS d ON d.oid = l.database
        WHERE d.datname = current_database() AND l.locktype = 'advisory' AND l.classid = 0 AND l.objid = 2 AND l.granted
    ) LOOP
        ASSERT clock_timestamp() < limit_time, 'nobody holds the lock';
        PERFORM pg_sleep(0.01);
    END LOOP;
END
$$;

-- step: the lock is still held
DO $$
BEGIN
    ASSERT EXISTS (
        SELECT FROM pg_locks AS l INNER JOIN pg_database AS d ON d.oid = l.database
        WHERE d.datname = current_database() AND l.locktype = 'advisory' AND l.classid = 0 AND l.objid = 2 AND l.granted
    ), 'a report with registered: true waited for the lock';
END
$$;
