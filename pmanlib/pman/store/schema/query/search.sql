-- SearchCommands is a general search over CommandConfig joined with
-- CommandState. sqlc cannot build a dynamic WHERE. The filter therefore arrives
-- as data. @groups is a JSON array of OR-groups. Each group is an array of
-- predicate objects {"doc","path","op","value"} that store/search.go builds and
-- validates. A row matches when every group holds at least one TRUE predicate.
-- The empty array matches every row. An empty group matches no row. The query
-- tests for a TRUE predicate (EXISTS ... WHERE pred). A test for the absence of
-- a false predicate would let a NULL predicate match.
--
-- "doc" selects the document a JSON path resolves against: the config blob,
-- the state blob, or the plain columns packed into one object. The packed
-- object lets columns and JSON fields share the operator code below. The
-- derived tables compute the resolved value and its kind once per predicate.
-- The kind folds true/false into "bool" and integer/real into "number".
-- Equality compares kinds to keep a JSON boolean apart from the number 1.
-- Ordering compares kinds because SQLite sorts every text value above every
-- number.
--
-- prefix/contains compare bytes with substr/instr. LIKE and GLOB would need
-- wildcard escaping, and LIKE ignores ASCII case. The BLOB casts make length
-- and substr count bytes, which keeps a value with an embedded NUL intact.
--
-- The ordering options are bound through the joined one-row table o. sqlc
-- v1.31.1 leaves parameters inside ORDER BY unbound.

-- name: SearchCommands :many
SELECT c.ID, c.Name, c.CreatedAt, c.JSON AS config_json,
       s.State, s.ExitCode, s.JSON AS state_json
FROM CommandConfig c
JOIN CommandState s ON c.ID = s.ID
JOIN (
  SELECT CAST(sqlc.arg(order_by) AS TEXT) AS order_by,
         CAST(sqlc.arg(order_desc) AS BOOLEAN) AS order_desc
) o
WHERE NOT EXISTS (
  SELECT 1 FROM json_each(CAST(sqlc.arg(groups) AS TEXT)) g
  WHERE NOT EXISTS (
    SELECT 1 FROM (
      SELECT d.op, d.doc, d.path, d.val,
             json_extract(d.doc, d.path) AS t,
             json_type(d.doc, d.path) AS t_type,
             CASE WHEN json_type(d.doc, d.path) IN ('true', 'false') THEN 'bool'
                  WHEN json_type(d.doc, d.path) IN ('integer', 'real') THEN 'number'
                  ELSE json_type(d.doc, d.path) END AS t_kind,
             CASE WHEN d.val_type IN ('true', 'false') THEN 'bool'
                  WHEN d.val_type IN ('integer', 'real') THEN 'number'
                  ELSE d.val_type END AS val_kind
      FROM (
        SELECT json_extract(p.value, '$.op') AS op,
               json_extract(p.value, '$.path') AS path,
               json_extract(p.value, '$.value') AS val,
               json_type(p.value, '$.value') AS val_type,
               CASE json_extract(p.value, '$.doc')
                 WHEN 'config' THEN c.JSON
                 WHEN 'state' THEN s.JSON
                 WHEN 'columns' THEN json_object(
                   'id', c.ID, 'name', c.Name, 'state', s.State,
                   'exit_code', s.ExitCode, 'created_at', c.CreatedAt)
               END AS doc
        FROM json_each(g.value) p
      ) d
    ) q
    WHERE CASE q.op
      WHEN 'eq' THEN q.t_kind = q.val_kind AND q.t = q.val
      WHEN 'ne' THEN NOT (q.t_kind IS q.val_kind AND q.t IS q.val)
      WHEN 'exists' THEN coalesce(q.t_type, 'null') <> 'null'
      WHEN 'not_exists' THEN coalesce(q.t_type, 'null') = 'null'
      WHEN 'prefix' THEN q.t_kind = 'text'
        AND substr(CAST(q.t AS BLOB), 1, length(CAST(q.val AS BLOB))) = CAST(q.val AS BLOB)
      WHEN 'contains' THEN q.t_kind = 'text'
        AND instr(CAST(q.t AS BLOB), CAST(q.val AS BLOB)) > 0
      WHEN 'lt' THEN q.t_kind = q.val_kind AND q.t_kind IN ('number', 'text') AND q.t < q.val
      WHEN 'le' THEN q.t_kind = q.val_kind AND q.t_kind IN ('number', 'text') AND q.t <= q.val
      WHEN 'gt' THEN q.t_kind = q.val_kind AND q.t_kind IN ('number', 'text') AND q.t > q.val
      WHEN 'ge' THEN q.t_kind = q.val_kind AND q.t_kind IN ('number', 'text') AND q.t >= q.val
      WHEN 'has' THEN q.t_type = 'array' AND EXISTS (
        SELECT 1 FROM json_each(q.doc, q.path) e
        WHERE e.value = q.val
          AND CASE WHEN e.type IN ('true', 'false') THEN 'bool'
                   WHEN e.type IN ('integer', 'real') THEN 'number'
                   ELSE e.type END = q.val_kind)
      ELSE 0
    END
  )
)
ORDER BY
  CASE WHEN o.order_desc THEN NULL
       ELSE CASE o.order_by
              WHEN 'name' THEN c.Name WHEN 'id' THEN c.ID ELSE c.CreatedAt END
  END ASC,
  CASE WHEN o.order_desc
       THEN CASE o.order_by
              WHEN 'name' THEN c.Name WHEN 'id' THEN c.ID ELSE c.CreatedAt END
  END DESC,
  c.ID
LIMIT CAST(sqlc.arg(row_limit) AS INTEGER) OFFSET CAST(sqlc.arg(row_offset) AS INTEGER);
