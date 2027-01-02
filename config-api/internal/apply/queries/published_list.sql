-- One statement, so number and list are from the same moment.
WITH newest_applied AS (
    SELECT max(a.revision_number) AS number FROM apply_result AS a WHERE a.result = 'applied'
), listed AS (
    -- Several servers can refuse one revision. The list names it once.
    SELECT p.revision_number, EXISTS (SELECT FROM refusal AS f WHERE f.revision_number = p.revision_number) AS refused
    FROM publication AS p
    WHERE p.revision_number >= coalesce((SELECT n.number FROM newest_applied AS n), 0)
)
SELECT
    c.number AS current,
    coalesce((SELECT n.number FROM newest_applied AS n), 0)::bigint AS newest_applied,
    ARRAY(SELECT l.revision_number FROM listed AS l ORDER BY l.revision_number)::bigint[] AS revisions,
    ARRAY(SELECT l.revision_number FROM listed AS l WHERE l.refused ORDER BY l.revision_number)::bigint[] AS refused
FROM current_publication AS c;
