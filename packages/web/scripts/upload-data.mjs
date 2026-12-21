/**
 * Publish exported demos: `npm run upload-data` for what demo-catalog does.
 *
 *   node scripts/upload-data.mjs              # every demo in public/data
 *   node scripts/upload-data.mjs nukepug      # just these
 *   node scripts/upload-data.mjs --unlist x   # take a demo off the site
 *   node scripts/upload-data.mjs --staging    # the samples, to staging
 *
 * The catalogue lives in the database now (packages/catalog,
 * docs/uploads.md): each demo is a row, and data/index.json is generated from
 * the rows and written to R2 by Go. This script used to build the index from
 * this machine's folders and merge it into the published one with wrangler;
 * that cannot work once uploads are processed on a machine that is not the
 * one publishing, so it hands over to `go run ./demo-catalog`, which reads
 * DATABASE_URL and the R2_* keys from packages/api/.env.
 *
 * Deliberately NOT part of CI: the payloads are built from .dem files that
 * never enter the repo, so publishing stays a thing a person does on purpose.
 */
import { spawnSync } from "node:child_process";
import { readdir, readFile, stat } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const web = join(here, "..");
const dataRoot = join(web, "public", "data");
const packages = join(web, "..");

const args = process.argv.slice(2);
const unlist = [];
const wanted = [];
let staging = false;
for (let i = 0; i < args.length; i++) {
  if (args[i] === "--staging") {
    staging = true;
  } else if (args[i] === "--unlist") {
    if (!args[i + 1] || args[i + 1].startsWith("--")) fail("--unlist needs a demo name");
    unlist.push(args[++i]);
  } else if (args[i] === "--dry-run" || args[i] === "--fresh") {
    fail(`${args[i]} is gone: the index is generated from the database now.\n` +
      "See what would change:  cd packages && go run ./demo-catalog publish -dry-run");
  } else if (!args[i].startsWith("--")) {
    wanted.push(args[i]);
  } else {
    fail(`unknown flag ${args[i]}`);
  }
}

// The bucket the Worker reads is the one wrangler.jsonc binds. Publishing
// anywhere else would succeed and show nothing, so the two must agree.
const bucket = await readBucketName(join(web, "wrangler.jsonc"), staging);
if (process.env.R2_BUCKET && process.env.R2_BUCKET !== bucket) {
  fail(`R2_BUCKET is ${process.env.R2_BUCKET}, but the Worker reads ${bucket} (wrangler.jsonc)`);
}
const env = { ...process.env, R2_BUCKET: bucket };

// --staging publishes with packages/api/.env.staging (docs/staging.md). A
// variable already set in the shell would win over that file, so refuse
// rather than put staging's bucket name beside production's database - and
// refuse a staging file that is a copy of production's.
const catalogFlags = [];
if (staging) {
  const stagingFile = join(packages, "api", ".env.staging");
  const settings = await readEnvFile(stagingFile);
  if (!settings) fail(`${stagingFile} does not exist; docs/staging.md says what goes in it`);
  for (const key of ["DATABASE_URL", "R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY"]) {
    if (process.env[key]) fail(`${key} is set in this shell and would win over .env.staging; unset it first`);
  }
  const production = await readEnvFile(join(packages, "api", ".env"));
  if (production?.DATABASE_URL && production.DATABASE_URL === settings.DATABASE_URL) {
    fail(".env.staging has the same DATABASE_URL as .env: that is production's database");
  }
  catalogFlags.push("-env", join("api", ".env.staging"));
}

if (unlist.length) go(["unlist", ...catalogFlags, ...unlist]);

if (wanted.length || !unlist.length) {
  let demos = wanted;
  if (!demos.length) {
    const entries = await readdir(dataRoot, { withFileTypes: true }).catch(() => []);
    demos = [];
    for (const e of entries.filter((e) => e.isDirectory())) {
      if (await stat(join(dataRoot, e.name, "movement.json")).catch(() => null)) demos.push(e.name);
    }
    if (staging) {
      // Staging gets the samples, not everything on this disk: it is a
      // place to test the site, and the samples are already public.
      const samples = [];
      for (const name of demos) {
        const info = await readFile(join(dataRoot, name, "info.json"), "utf8").then(JSON.parse).catch(() => ({}));
        if (info.sample === true) samples.push(name);
      }
      demos = samples;
      if (!demos.length) fail("no demo in public/data is marked sample: name the ones to publish to staging");
    }
    if (!demos.length) fail(`${dataRoot} holds no demos\nExport one first:  cd packages && go run ./demo-export <file.dem>`);
  }
  go(["put", ...catalogFlags, ...demos]);
}

function go(argv) {
  const r = spawnSync("go", ["run", "./demo-catalog", ...argv],
    { cwd: packages, stdio: "inherit", env, shell: process.platform === "win32" });
  if (r.error) fail(`could not run go: ${r.error.message}`);
  if (r.status !== 0) process.exit(r.status ?? 1);
}

async function readBucketName(configPath, staging) {
  const text = await readFile(configPath, "utf8");
  // Enough of a JSONC reader for this file: its comments are whole lines.
  let config;
  try {
    config = JSON.parse(text.replace(/^\s*\/\/.*$/gm, ""));
  } catch (err) {
    fail(`could not read ${configPath}: ${err.message}`);
  }
  const scope = staging ? config.env?.staging : config;
  const name = scope?.r2_buckets?.find((b) => b.binding === "DEMOS")?.bucket_name;
  if (!name) fail(`no DEMOS bucket in ${configPath}${staging ? " (env.staging)" : ""}`);
  return name;
}

/** KEY=value lines, as packages/envfile reads them; null if the file is absent. */
async function readEnvFile(path) {
  const text = await readFile(path, "utf8").catch(() => null);
  if (text === null) return null;
  const out = {};
  for (let line of text.split(/\r?\n/)) {
    line = line.trim().replace(/^export /, "");
    if (!line || line.startsWith("#")) continue;
    const at = line.indexOf("=");
    if (at <= 0) continue;
    out[line.slice(0, at).trim()] = line.slice(at + 1).trim().replace(/^(["'])(.*)\1$/, "$2");
  }
  return out;
}

function fail(message) {
  console.error(message);
  process.exit(1);
}
