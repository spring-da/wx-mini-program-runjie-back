-- Read-only inventory for review. Saved drafts can refer to unassociated photos.
SELECT m.id, m.object_key, m.purpose, m.created_at
FROM rj_media AS m
WHERE m.created_at < now() - interval '30 days'
  AND NOT EXISTS (
    SELECT FROM rj_orders AS o WHERE o.data->'mediaIds' ? m.id
  )
  AND NOT EXISTS (
    SELECT FROM rj_content AS c
    WHERE c.data->'mediaIds' ? m.id OR c.data->'beforeMediaIds' ? m.id
  )
  AND NOT EXISTS (
    SELECT FROM rj_home_carousel AS r
    CROSS JOIN LATERAL jsonb_array_elements(
      CASE WHEN jsonb_typeof(r.data) = 'array' THEN r.data ELSE '[]'::jsonb END
    ) AS slide
    WHERE slide->>'mediaId' = m.id
  )
ORDER BY m.created_at, m.id
LIMIT 1000;
