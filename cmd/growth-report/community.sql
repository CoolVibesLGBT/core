-- $1 is the first excluded UTC midnight. Never select profile or post content.
WITH members AS (
  SELECT id, created_at AS joined, privacy_level
  FROM users
  WHERE domain = 'coolvibes' AND deleted_at IS NULL AND is_bot = false
    AND user_role IN ('user', 'verified', 'unverified')
    AND lower(user_name) <> ALL($2::text[])
    AND created_at < $1::timestamptz
), contributions AS (
  SELECT p.author_id, p.parent_id, p.created_at AS contributed,
         p.created_at::date - m.joined::date AS day_number
  FROM posts p JOIN members m ON m.id = p.author_id
  WHERE p.domain = 'coolvibes' AND p.deleted_at IS NULL AND p.published
    AND m.privacy_level = 'public' AND p.audience = 'public'
    AND p.post_kind IN ('status', 'post', 'timeline', 'generic', 'event', 'video')
    AND p.created_at >= $1::timestamptz - interval '31 days'
    AND p.created_at >= m.joined AND p.created_at < $1::timestamptz
), cohorts AS (
  -- A 30-day registration window for each age. Every measured day has finished.
  SELECT age, count(m.id) AS eligible, count(c.author_id) AS contributors
  FROM (VALUES (1), (7), (30)) AS ages(age)
  LEFT JOIN members m ON m.joined::date >= $1::timestamptz::date - age - 30
                     AND m.joined::date < $1::timestamptz::date - age
  LEFT JOIN (SELECT DISTINCT author_id, day_number FROM contributions) c
    ON c.author_id = m.id AND c.day_number = age
  GROUP BY age
)
SELECT jsonb_build_object(
  'registrations_30d', (SELECT count(*) FROM members WHERE joined >= $1::timestamptz - interval '30 days'),
  'first_24h', (
    SELECT jsonb_build_object('eligible', count(*), 'contributors', count(first_post.author_id))
    FROM members m LEFT JOIN (
      SELECT author_id, min(contributed) AS first_at FROM contributions GROUP BY author_id
    ) first_post ON first_post.author_id = m.id AND first_post.first_at < m.joined + interval '24 hours'
    WHERE m.joined >= $1::timestamptz - interval '31 days' AND m.joined < $1::timestamptz - interval '1 day'
  ),
  'public_contributors_7d', (SELECT count(DISTINCT author_id) FROM contributions
                            WHERE contributed >= $1::timestamptz - interval '7 days'),
  'replies_to_others_7d', (
    SELECT count(*) FROM contributions c JOIN posts p ON p.id = c.parent_id
    JOIN members m ON m.id = p.author_id
    WHERE c.contributed >= $1::timestamptz - interval '7 days' AND c.author_id <> p.author_id
      AND p.domain = 'coolvibes' AND p.published AND m.privacy_level = 'public' AND p.audience = 'public' AND p.deleted_at IS NULL
      AND p.post_kind IN ('status', 'post', 'timeline', 'generic', 'event', 'video')
  ),
  'public_contribution_by_signup_day', (
    SELECT jsonb_object_agg('d' || age, jsonb_build_object(
      'eligible', eligible, 'contributors', contributors,
      'percent', round(contributors * 100.0 / nullif(eligible, 0), 2)
    )) FROM cohorts
  )
)
