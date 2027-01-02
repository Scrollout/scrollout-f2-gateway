SELECT s.report_number, s.removed_at IS NULL AS is_registered
FROM server AS s
WHERE s.name = @name;
