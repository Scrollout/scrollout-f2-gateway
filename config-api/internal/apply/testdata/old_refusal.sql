-- A refusal of the newest published revision from before the reports: it names no server.
INSERT INTO refusal (revision_number, reason) SELECT number, 'invalidContent' FROM current_publication;
