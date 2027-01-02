-- A registration and the results of the changes never run at the same time. The lock ends with the transaction.
-- It is a statement of its own: the next one then sees each registration that this one waited for.
SELECT pg_advisory_xact_lock(2);
