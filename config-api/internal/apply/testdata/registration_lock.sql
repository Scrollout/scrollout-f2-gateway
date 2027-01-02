-- Gives an error while nobody has the lock of registration.sql (granted is true), or while nobody waits for it (granted is false).
SELECT 1 / count(*)
FROM pg_locks AS l
INNER JOIN pg_database AS d ON d.oid = l.database
WHERE l.locktype = 'advisory' AND l.objid = 2 AND l.granted = @granted AND d.datname = current_database();
