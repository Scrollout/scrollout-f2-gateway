SELECT NOT EXISTS (
    SELECT FROM unnest(@numbers::bigint[]) AS n (number)
    WHERE NOT EXISTS (SELECT FROM publication AS p WHERE p.revision_number = n.number)
);
