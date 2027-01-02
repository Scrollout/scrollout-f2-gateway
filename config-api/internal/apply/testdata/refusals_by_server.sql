-- The oldest refused revision has one refusal for each server, with the own reason of this server.
DO $$ BEGIN ASSERT (
    SELECT array_agg(server_name || ' ' || reason ORDER BY server_name) = '{mail-1 cannotStoreRevision,mail-2 invalidContent}'
    FROM refusal WHERE revision_number = (SELECT min(revision_number) FROM refusal)
); END $$;
