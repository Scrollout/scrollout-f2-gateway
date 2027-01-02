-- Server b now uses 200 too.
UPDATE server SET report_number = 2, reported_at = clock_timestamp(), has_mark = true, current_revision = 200 WHERE name = 'b';
