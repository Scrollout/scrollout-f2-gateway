-- An administrator removes a mail server. Its row and its last report stay.
UPDATE server SET report_number = report_number + 1, removed_at = clock_timestamp() WHERE name = @name;
