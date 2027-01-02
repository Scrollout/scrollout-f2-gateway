-- A registration and the results of the changes never run at the same time. The lock ends with the transaction.
SELECT pg_advisory_xact_lock(2);
