-- Schema for the hosted viewer: who signed in, which demos exist, and the
-- work queue that turns an upload into something the frontend can draw.
--
-- Read by BOTH Atlas (to generate migrations) and sqlc (to generate Go), so
-- it is plain SQL rather than Atlas HCL. One source of truth for both.
--
-- Deliberately absent: tick data. Ticks live in Parquet next to the demo, not
-- in Postgres. 100 demos is ~316M tick rows, and the access pattern is "give
-- me one whole round", which is a file read rather than a query. This database
-- exists to find things, not to store them.

-- Steam is the identity provider, so the steamid IS the user. It is also the
-- join key already present in every parsed CSV, which is why Steam login was
-- worth preferring over email: "my games" needs no extra mapping step.
CREATE TABLE users (
    steamid       bigint      PRIMARY KEY,
    display_name  text        NOT NULL,
    avatar_url    text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TYPE demo_status AS ENUM ('uploading', 'queued', 'parsing', 'ready', 'failed');

-- A demo contains ten people's data, so who may see it is a real decision
-- rather than a default. 'private' is the uploader only; 'link' is anyone
-- holding the id; 'public' is listed; 'pros' is listed for accounts holding
-- pros.view (the pro-viewer role): the pros' games. Appended, not in order of
-- reach, because Postgres adds an enum value at the end.
CREATE TYPE demo_visibility AS ENUM ('private', 'link', 'public', 'pros');

-- What a person says the game was. Undeclared (null) is listed as "unknown".
CREATE TYPE demo_kind AS ENUM ('pug', 'match');

-- The catalogue: every demo the site can show is a row here, uploaded through
-- the site or published by hand with demo-export. data/index.json, which the
-- Worker reads to decide who sees what, is generated from this table and is
-- never edited on its own (packages/catalog). See docs/uploads.md.
CREATE TABLE demos (
    id                uuid            PRIMARY KEY DEFAULT gen_random_uuid(),

    -- The demo's name on the site: data/<name>/ in storage, ?demo=<name> in
    -- the address. Restricted to what is safe in both without escaping.
    name              text            NOT NULL UNIQUE
                      CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),

    -- Content address of the original .dem. The dedup key: a demo uploaded
    -- twice is parsed once ever, and the second uploader gets an instant
    -- result. Null for a demo published by hand from files without it.
    sha256            char(64)        UNIQUE,

    -- Set for uploads through the site; null for a demo published by hand.
    uploaded_by       bigint          REFERENCES users (steamid),
    original_filename text,
    size_bytes        bigint,

    status            demo_status     NOT NULL DEFAULT 'uploading',

    -- DECLARED by a person, never guessed: who may see it and what it was.
    -- This is info.json's half of an index entry (scripts/demo-info.mjs).
    visibility        demo_visibility NOT NULL DEFAULT 'private',
    -- Whose demo it is, a 64-bit steamid. Not a reference to users: a demo
    -- can belong to someone who has never signed in.
    owner             bigint,
    kind              demo_kind,
    event             text,
    played_on         date,
    title             text,
    -- What a signed-out visitor is shown. The Worker would refuse a private
    -- sample to exactly the people it is for, so the database refuses it.
    sample            boolean         NOT NULL DEFAULT false,
    CONSTRAINT demos_sample_is_public CHECK (NOT sample OR visibility = 'public'),

    -- MEASURED from movement.json when it is built: the measured half of an
    -- index entry (games, map, rounds, players, kb, seconds, score, lines),
    -- exactly as the index carries it. Which pros are in the demo is NOT
    -- stored: it is matched against pro_accounts when the index is generated,
    -- so adding a pro lists their existing games without reprocessing.
    summary           jsonb,

    -- Populated once parsing succeeds; null until then.
    map               text,
    tick_rate         real,
    rounds            integer,
    -- False when the recording cut off before the last round's official end.
    -- Routinely false on a normal demo - see round-collector-schema.md.
    complete          boolean,

    -- Which collector produced the output, so "reprocess everything older
    -- than X" is a query rather than a guess.
    schema_version    text,
    collector_version text,

    created_at        timestamptz     NOT NULL DEFAULT now(),
    parsed_at         timestamptz,

    -- Set for uploads through the admin dashboard: the admin account's email
    -- (its foreign key is below, after admins). A pro's game belongs to no
    -- site account, so it is uploaded from the dashboard, declared as it
    -- starts, and owned by nobody. One upload has one uploader.
    uploaded_by_admin text,
    CONSTRAINT demos_one_uploader CHECK (uploaded_by IS NULL OR uploaded_by_admin IS NULL)
);

CREATE INDEX demos_uploaded_by_idx ON demos (uploaded_by, created_at DESC);
CREATE INDEX demos_uploaded_by_admin_idx ON demos (uploaded_by_admin, created_at DESC);
CREATE INDEX demos_status_idx      ON demos (status);

-- One row per player per demo. Exists so "my games" is a single indexed
-- lookup on steamid instead of opening every demo's parsed output, and so the
-- demo list can show K/D/A without touching Parquet at all.
CREATE TABLE demo_players (
    demo_id   uuid   NOT NULL REFERENCES demos (id) ON DELETE CASCADE,
    steamid   bigint NOT NULL,
    name      text   NOT NULL,
    -- Roster index, stable across the halftime side swap - NOT the CS team
    -- number, which changes at half.
    team      smallint NOT NULL,
    kills     integer  NOT NULL DEFAULT 0,
    deaths    integer  NOT NULL DEFAULT 0,
    assists   integer  NOT NULL DEFAULT 0,

    PRIMARY KEY (demo_id, steamid)
);

CREATE INDEX demo_players_steamid_idx ON demo_players (steamid);

-- The pro catalogue: who has a section on the site's Pros page. Which demos
-- a pro is in is NOT stored: it is matched against their accounts when the
-- index is generated (catalog.Index), so adding a pro, or an account, lists
-- every game they were already in without reprocessing. Edited from the
-- dashboard (pros.manage); the site reads it from data/index.json, which
-- carries the list beside the demos it was matched against.
CREATE TABLE pros (
    -- In the address (?view=pros&pro=<slug>) and in every index entry, so
    -- never changed once made: a rename changes name.
    slug       text        PRIMARY KEY CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,31}$'),
    name       text        NOT NULL CHECK (length(name) >= 1 AND length(name) <= 64 AND name = btrim(name)),
    team       text        CHECK (team IS NULL OR (length(team) >= 1 AND length(team) <= 64 AND team = btrim(team))),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Every Steam account a pro plays on: pros pug on alternates, and a game on
-- any of them is theirs. An account is one pro's, so it is the key. Not a
-- reference to users: a pro need never sign in.
CREATE TABLE pro_accounts (
    steamid bigint NOT NULL PRIMARY KEY CHECK (steamid BETWEEN 76561197960265729 AND 76561202255233023),
    slug    text   NOT NULL REFERENCES pros (slug) ON DELETE CASCADE
);

CREATE INDEX pro_accounts_slug_idx ON pro_accounts (slug);

CREATE TYPE job_state AS ENUM ('queued', 'running', 'done', 'failed');

-- Parsing takes 12-35s, far past any HTTP timeout, so uploads enqueue work
-- rather than doing it inline. Postgres is the queue: SELECT ... FOR UPDATE
-- SKIP LOCKED is sufficient at this scale and avoids running a broker for one
-- queue. attempts + locked_at are what let a crashed worker's job be retried
-- instead of being lost.
CREATE TABLE jobs (
    id         bigserial   PRIMARY KEY,
    demo_id    uuid        NOT NULL REFERENCES demos (id) ON DELETE CASCADE,
    state      job_state   NOT NULL DEFAULT 'queued',
    attempts   integer     NOT NULL DEFAULT 0,
    last_error text,
    locked_at  timestamptz,
    -- The worker running it: workers.name.
    locked_by  text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),

    -- The latest attempt: when it started and ended, and how long each step
    -- took in milliseconds ({"download": 8123, "process": 10950, ...}). So
    -- "why was that one slow" is a query, wherever the worker ran. The
    -- attempt's full log is in the bucket at logs/jobs/<id>-<attempt>.txt.
    started_at  timestamptz,
    finished_at timestamptz,
    steps       jsonb
);

-- The claim query orders by this; partial index keeps it to live work only.
CREATE INDEX jobs_claimable_idx ON jobs (created_at) WHERE state = 'queued';
CREATE UNIQUE INDEX jobs_one_live_per_demo_idx ON jobs (demo_id)
    WHERE state IN ('queued', 'running');

-- Every demo-worker that has run, and when it was last alive. A worker
-- reports in every 30 seconds while it runs, so "nobody has reported in for
-- two minutes" is how the site knows an upload is waiting on a machine that
-- is off (the owner's PC asleep) rather than on a slow parse.
CREATE TABLE workers (
    -- The machine's host name: one row per machine, however often it restarts.
    name       text        PRIMARY KEY,
    version    text        NOT NULL,
    started_at timestamptz NOT NULL,
    seen_at    timestamptz NOT NULL,
    -- What it is processing now; null when idle.
    job_id     bigint
);

-- Who may do what (packages/iam). There are two kinds of account, and they
-- never overlap: ADMIN accounts are email addresses, signed in to the admin
-- dashboard through Cloudflare Access; SITE accounts are Steam accounts,
-- signed in to the public site. Each role is for one of the two, and the
-- foreign keys below hold every grant to its role's scope - an admin role
-- cannot be granted to a steamid, nor a site role to an email, whatever the
-- code above does.
CREATE TYPE role_scope AS ENUM ('admin', 'site');

-- A role is a named set of permissions. The permissions themselves are not
-- rows: they are what the code checks, so they are constants in
-- iam/permissions.go, and a name here that the code no longer knows is
-- ignored rather than trusted.
--
-- The built-in roles (owner, admin, observer; uploader) are rewritten from
-- the code each time the API starts, so a permission added later reaches
-- them without a migration. Only the roles someone creates are edited here.
CREATE TABLE roles (
    name        text        PRIMARY KEY CHECK (name ~ '^[a-z][a-z0-9-]{0,31}$'),
    -- Set when the role is made and never changed: changing it would leave
    -- every holder with a role their kind of account cannot hold.
    scope       role_scope  NOT NULL,
    description text        NOT NULL DEFAULT '',
    -- '*' is every admin permission, including ones added after the grant:
    -- the owner role, so whoever runs the site never loses a new switch.
    permissions text[]      NOT NULL DEFAULT '{}',
    builtin     boolean     NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    -- The target of the scoped foreign keys below.
    UNIQUE (name, scope)
);

-- Steam accounts holding site roles. Not a reference to users, so someone
-- can be granted a role before they have ever signed in - inviting an
-- uploader by steamid, as the old uploaders table (dropped January 2027)
-- allowed. Asked on every
-- request rather than cached, so a revoke takes effect at once.
CREATE TABLE site_members (
    steamid    bigint      NOT NULL,
    role       text        NOT NULL,
    -- Always 'site': here only so the foreign key can name it.
    scope      role_scope  NOT NULL DEFAULT 'site' CHECK (scope = 'site'),
    -- Who they are, for whoever reads the list later: a steamid says nothing.
    note       text,
    -- The admin account that granted it; null from the command line.
    granted_by text,
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (steamid, role),
    FOREIGN KEY (role, scope) REFERENCES roles (name, scope) ON DELETE CASCADE
);

CREATE INDEX site_members_role_idx ON site_members (role);

-- Admin accounts: an email address, as Cloudflare Access reports it,
-- lowercased. A row exists while the account holds at least one role
-- (iam.RevokeAdmin removes it with the last). Holding a role here is what
-- the API checks; reaching the dashboard at all is Cloudflare Access's
-- policy, and docs/admin.md has the two together.
CREATE TABLE admins (
    email        text        PRIMARY KEY CHECK (email = lower(email) AND email ~ '^[^@\s]+@[^@\s]+\.[^@\s]+$'),
    note         text,
    -- The admin account that added it; null from the command line.
    added_by     text,
    added_at     timestamptz NOT NULL DEFAULT now(),
    -- The last request it made to the dashboard, to the minute.
    last_seen_at timestamptz
);

-- Which admin uploaded a demo (demos, above, is defined before admins). An
-- admin account that is removed leaves its uploads behind, uploaded by
-- nobody now; the audit log still names who it was.
ALTER TABLE demos ADD CONSTRAINT demos_uploaded_by_admin_fkey
    FOREIGN KEY (uploaded_by_admin) REFERENCES admins (email) ON DELETE SET NULL;

CREATE TABLE admin_members (
    email      text        NOT NULL REFERENCES admins (email) ON DELETE CASCADE,
    role       text        NOT NULL,
    -- Always 'admin': here only so the foreign key can name it.
    scope      role_scope  NOT NULL DEFAULT 'admin' CHECK (scope = 'admin'),
    granted_by text,
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (email, role),
    FOREIGN KEY (role, scope) REFERENCES roles (name, scope) ON DELETE CASCADE
);

CREATE INDEX admin_members_role_idx ON admin_members (role);

-- Every change made through the dashboard or demo-catalog's role commands:
-- who did what to which thing. Written in the same transaction as the change
-- it describes, so the log cannot claim something that did not happen.
CREATE TABLE audit_log (
    id     bigserial   PRIMARY KEY,
    at     timestamptz NOT NULL DEFAULT now(),
    -- The admin account's email; null for the command line, which has the
    -- database URL and no sign-in.
    actor  text,
    -- A dotted verb: admin.grant, member.grant, role.update, demo.update...
    action text        NOT NULL,
    -- A steamid, an email, a role, a demo or a job, as the action says.
    target text        NOT NULL DEFAULT '',
    detail jsonb
);

CREATE INDEX audit_log_at_idx ON audit_log (at DESC);

CREATE TYPE event_kind AS ENUM ('view', 'error');

-- How the site is used, reported by the page itself (web/src/telemetry.ts):
-- one row per page view, and one per script error. From the browser rather
-- than the Worker because the Worker never sees a page change - the app
-- routes by query string without reloading - and because a crawler that runs
-- no script reports nothing, which is most of the filtering a small site
-- needs. Deleted after 180 days (api/internal/telemetry).
--
-- No IP address, no user agent string. A visitor is a random id the page
-- keeps in localStorage: enough to count people, and nothing to identify
-- them by.
CREATE TABLE events (
    id       bigserial   PRIMARY KEY,
    at       timestamptz NOT NULL DEFAULT now(),
    kind     event_kind  NOT NULL,
    visitor  uuid        NOT NULL,
    -- From the session cookie, by the API - never from the request body.
    steamid  bigint,
    -- The route's view (home, viewer, analytics, pros, admin...), and the
    -- demo it showed, if any.
    view     text        NOT NULL,
    demo     text,
    -- The host a visit came from, never the full URL: a referring URL can
    -- carry someone else's query string.
    referrer text,
    -- 'mobile' or 'desktop', by screen width.
    device   text,
    -- An error's message, cut to 500 characters.
    detail   text
);

CREATE INDEX events_at_idx ON events (at);
CREATE INDEX events_steamid_idx ON events (steamid, at) WHERE steamid IS NOT NULL;

-- The API's own requests, counted per minute, per route and status
-- (api/internal/telemetry). Counted in memory and written once a minute, so
-- a request costs no database write. Several API instances add into the same
-- row. Deleted after 90 days.
CREATE TABLE api_metrics (
    minute   timestamptz NOT NULL,
    -- The ServeMux pattern ("GET /uploads/{id}/complete"), not the path, so
    -- one route is one row whatever ids it was called with.
    route    text        NOT NULL,
    status   smallint    NOT NULL,
    count    integer     NOT NULL,
    total_ms bigint      NOT NULL,
    max_ms   integer     NOT NULL,
    -- How many requests took at most 10, 25, 50, 100, 250, 500, 1000, 2500
    -- ms, and longer: telemetry.Bounds. A latency percentile cannot be added
    -- up from averages, but it can from a histogram.
    buckets  integer[]   NOT NULL,
    PRIMARY KEY (minute, route, status)
);
