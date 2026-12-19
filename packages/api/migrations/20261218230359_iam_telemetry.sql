-- Create enum type "role_scope"
CREATE TYPE "role_scope" AS ENUM ('admin', 'site');
-- Create enum type "event_kind"
CREATE TYPE "event_kind" AS ENUM ('view', 'error');
-- Create "admins" table
CREATE TABLE "admins" (
  "email" text NOT NULL,
  "note" text NULL,
  "added_by" text NULL,
  "added_at" timestamptz NOT NULL DEFAULT now(),
  "last_seen_at" timestamptz NULL,
  PRIMARY KEY ("email"),
  CONSTRAINT "admins_email_check" CHECK ((email = lower(email)) AND (email ~ '^[^@\s]+@[^@\s]+\.[^@\s]+$'::text))
);
-- Create "api_metrics" table
CREATE TABLE "api_metrics" (
  "minute" timestamptz NOT NULL,
  "route" text NOT NULL,
  "status" smallint NOT NULL,
  "count" integer NOT NULL,
  "total_ms" bigint NOT NULL,
  "max_ms" integer NOT NULL,
  "buckets" integer[] NOT NULL,
  PRIMARY KEY ("minute", "route", "status")
);
-- Create "audit_log" table
CREATE TABLE "audit_log" (
  "id" bigserial NOT NULL,
  "at" timestamptz NOT NULL DEFAULT now(),
  "actor" text NULL,
  "action" text NOT NULL,
  "target" text NOT NULL DEFAULT '',
  "detail" jsonb NULL,
  PRIMARY KEY ("id")
);
-- Create index "audit_log_at_idx" to table: "audit_log"
CREATE INDEX "audit_log_at_idx" ON "audit_log" ("at" DESC);
-- Create "events" table
CREATE TABLE "events" (
  "id" bigserial NOT NULL,
  "at" timestamptz NOT NULL DEFAULT now(),
  "kind" "event_kind" NOT NULL,
  "visitor" uuid NOT NULL,
  "steamid" bigint NULL,
  "view" text NOT NULL,
  "demo" text NULL,
  "referrer" text NULL,
  "device" text NULL,
  "detail" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "events_at_idx" to table: "events"
CREATE INDEX "events_at_idx" ON "events" ("at");
-- Create index "events_steamid_idx" to table: "events"
CREATE INDEX "events_steamid_idx" ON "events" ("steamid", "at") WHERE (steamid IS NOT NULL);
-- Create "roles" table
CREATE TABLE "roles" (
  "name" text NOT NULL,
  "scope" "role_scope" NOT NULL,
  "description" text NOT NULL DEFAULT '',
  "permissions" text[] NOT NULL DEFAULT '{}',
  "builtin" boolean NOT NULL DEFAULT false,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("name"),
  CONSTRAINT "roles_name_scope_key" UNIQUE ("name", "scope"),
  CONSTRAINT "roles_name_check" CHECK (name ~ '^[a-z][a-z0-9-]{0,31}$'::text)
);
-- Create "admin_members" table
CREATE TABLE "admin_members" (
  "email" text NOT NULL,
  "role" text NOT NULL,
  "scope" "role_scope" NOT NULL DEFAULT 'admin',
  "granted_by" text NULL,
  "granted_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("email", "role"),
  CONSTRAINT "admin_members_email_fkey" FOREIGN KEY ("email") REFERENCES "admins" ("email") ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT "admin_members_role_scope_fkey" FOREIGN KEY ("role", "scope") REFERENCES "roles" ("name", "scope") ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT "admin_members_scope_check" CHECK (scope = 'admin'::role_scope)
);
-- Create index "admin_members_role_idx" to table: "admin_members"
CREATE INDEX "admin_members_role_idx" ON "admin_members" ("role");
-- Create "site_members" table
CREATE TABLE "site_members" (
  "steamid" bigint NOT NULL,
  "role" text NOT NULL,
  "scope" "role_scope" NOT NULL DEFAULT 'site',
  "note" text NULL,
  "granted_by" text NULL,
  "granted_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("steamid", "role"),
  CONSTRAINT "site_members_role_scope_fkey" FOREIGN KEY ("role", "scope") REFERENCES "roles" ("name", "scope") ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT "site_members_scope_check" CHECK (scope = 'site'::role_scope)
);
-- Create index "site_members_role_idx" to table: "site_members"
CREATE INDEX "site_members_role_idx" ON "site_members" ("role");
-- The allowlist becomes the 'uploader' site role, with everyone on it.
-- Written by hand: Atlas diffs structure, not data. The role's description
-- and permissions are rewritten from iam/permissions.go when the API starts;
-- this row only has to exist for the members to reference it.
INSERT INTO "roles" ("name", "scope", "description", "permissions", "builtin")
VALUES ('uploader', 'site', 'Uploads demos through the site.', '{demos.upload}', true)
ON CONFLICT ("name") DO NOTHING;
INSERT INTO "site_members" ("steamid", "role", "note", "granted_at")
SELECT "steamid", 'uploader', "note", "added_at" FROM "uploaders"
ON CONFLICT DO NOTHING;
