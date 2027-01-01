-- Drop "uploaders" table: retired by *_iam_telemetry, which copied every row
-- into site_members as the uploader role. Nothing has read it since (#6).
DROP TABLE "uploaders";
