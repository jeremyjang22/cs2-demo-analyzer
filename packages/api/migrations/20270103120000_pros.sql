-- Create "pros" table: the pro catalogue, moved from web/src/pros.json (#20)
CREATE TABLE "pros" (
  "slug" text NOT NULL,
  "name" text NOT NULL,
  "team" text NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("slug"),
  CONSTRAINT "pros_name_check" CHECK ((length(name) >= 1) AND (length(name) <= 64) AND (name = btrim(name))),
  CONSTRAINT "pros_slug_check" CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,31}$'::text),
  CONSTRAINT "pros_team_check" CHECK ((team IS NULL) OR ((length(team) >= 1) AND (length(team) <= 64) AND (team = btrim(team))))
);
-- Create "pro_accounts" table
CREATE TABLE "pro_accounts" (
  "steamid" bigint NOT NULL,
  "slug" text NOT NULL,
  PRIMARY KEY ("steamid"),
  CONSTRAINT "pro_accounts_slug_fkey" FOREIGN KEY ("slug") REFERENCES "pros" ("slug") ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT "pro_accounts_steamid_check" CHECK ((steamid >= '76561197960265729'::bigint) AND (steamid <= '76561202255233023'::bigint))
);
-- Create index "pro_accounts_slug_idx" to table: "pro_accounts"
CREATE INDEX "pro_accounts_slug_idx" ON "pro_accounts" ("slug");
-- The catalogue as web/src/pros.json held it when it moved here. Public
-- already: the file was in this repository and in the site's bundle.
INSERT INTO "pros" ("slug", "name") VALUES ('m0nesy', 'm0NESY');
INSERT INTO "pro_accounts" ("steamid", "slug") VALUES (76561198074762801, 'm0nesy');
