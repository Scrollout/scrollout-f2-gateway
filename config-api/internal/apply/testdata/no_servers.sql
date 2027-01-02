-- config-worker can still publish, but it cannot read the reports.
REVOKE SELECT ON server FROM "config-worker";
