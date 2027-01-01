import { useEffect, useMemo, useRef, useState } from "react";
import type { DemoSummary } from "../payload";
import { loadClips, type ClipList } from "../pov";
import { demoLabel, mapLabel, type Pro } from "../pros";
import {
  bySpawn, clock, duration, groupsFor, homeView, loadRounds, optionCounts, passes, proRounds, toggle,
  type Filters, type Group, type HeatMode, type Row, type RoundsFile,
} from "../rounds";
import PovPlayer, { type PlayRequest } from "./PovPlayer";
import RoundsMap, { SIDE_COLOR, type MapMode, type Trail } from "./RoundsMap";
import Segmented from "./Segmented";

interface Props {
  pro: Pro;
  /** Their games this viewer may see: each one's rounds.json is loaded. */
  demos: DemoSummary[];
}

type Loaded = { files: RoundsFile[]; clips: Map<string, ClipList>; missing: string[]; error: string | null };

/**
 * A pro's rounds: every round they played in the games given, labelled and
 * filterable, on the whole map - the routes from each spawn, where they spend
 * their rounds, or every round replayed together from freeze end.
 *
 * Each game's rounds.json is loaded and the games combined here, so the tab
 * always covers exactly the games this viewer may open: the Worker refuses
 * the rest, as it refuses their payloads. So with each game's clips.json: the
 * rounds recorded from their point of view, which the POV view plays.
 */
export default function ProRounds({ pro, demos }: Props) {
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const names = demos.map((d) => d.name).join("\n");

  useEffect(() => {
    let live = true;
    setLoaded(null);
    const list = names ? names.split("\n") : [];
    Promise.all([Promise.allSettled(list.map(loadRounds)), Promise.allSettled(list.map(loadClips))]).then(([results, clipResults]) => {
      if (!live) return;
      const files: RoundsFile[] = [], missing: string[] = [];
      let error: string | null = null;
      results.forEach((r, i) => {
        if (r.status === "fulfilled" && r.value) files.push(r.value);
        else if (r.status === "fulfilled") missing.push(list[i]);
        else error = String(r.reason);
      });
      // A game without clips is the usual case, and a clip list that fails
      // to load costs only its videos: neither is worth a warning.
      const clips = new Map<string, ClipList>();
      clipResults.forEach((r, i) => { if (r.status === "fulfilled" && r.value) clips.set(list[i], r.value); });
      setLoaded({ files, clips, missing, error });
    });
    return () => { live = false; };
  }, [names]);

  const maps = useMemo(() => (loaded ? proRounds(loaded.files, pro.steamids, loaded.clips) : []), [loaded, pro.steamids]);
  const labels = useMemo(() => new Map(demos.map((d) => [d.name, demoLabel(d)])), [demos]);

  if (!loaded) return <p className="home-empty muted">Loading {pro.name}'s rounds…</p>;
  return (
    <>
      {loaded.error && <p className="home-empty">Some of the rounds did not load: {loaded.error}</p>}
      {loaded.missing.length > 0 && (
        <p className="subject">
          {loaded.missing.length} of {demos.length} games have no rounds published yet, and are left out until they are exported again.
        </p>
      )}
      {maps.length === 0
        ? <p className="home-empty muted">No rounds of {pro.name}'s are published yet.</p>
        : <Rounds pro={pro} maps={maps} labels={labels} />}
    </>
  );
}

function Rounds({ pro, maps, labels }: { pro: Pro; maps: ReturnType<typeof proRounds>; labels: Map<string, string> }) {
  const [mapName, setMapName] = useState(maps[0].map);
  const m = maps.find((x) => x.map === mapName) ?? maps[0];
  const [filters, setFilters] = useState<Filters>({});
  useEffect(() => setFilters({}), [m.map]); // spawn names and games are the map's own
  const groups = useMemo(() => groupsFor(m), [m]);
  const view = useMemo(() => homeView(m), [m]);

  // The map, or the rounds recorded from their point of view. In the POV
  // view every count is of recorded rounds, so a filter never offers rounds
  // there is nothing to play for.
  const recorded = useMemo(() => m.rows.filter((r) => r.clip), [m]);
  const [screen, setScreen] = useState<"map" | "pov">("map");
  const pov = screen === "pov" && recorded.length > 0;
  const base = pov ? recorded : m.rows;
  const [request, setRequest] = useState<PlayRequest | null>(null);

  const shown = useMemo(() => base.filter((r) => passes(r, groups, filters)), [base, groups, filters]);
  const spawnBase = useMemo(() => base.filter((r) => passes(r, groups, filters, "spawn")), [base, groups, filters]);
  const atSpawn = useMemo(() => {
    const c = new Map<string, number>();
    for (const r of spawnBase) c.set(r.spawn, (c.get(r.spawn) ?? 0) + 1);
    return c;
  }, [spawnBase]);

  const [mode, setMode] = useState<MapMode>("routes");
  const [heat, setHeat] = useState<HeatMode>("time");
  const [hover, setHover] = useState<string | null>(null);
  const [pinned, setPinned] = useState<string | null>(null);
  const focus = hover ?? pinned;
  const focusRow = focus ? m.rows.find((r) => r.key === focus) ?? null : null;

  const picked = filters.spawn ?? [];
  // One click, one spawn: a click replaces the choice, a second clears it.
  // The Spawn dropdown still takes several.
  const pickSpawn = (name: string) =>
    setFilters({ ...filters, spawn: picked.length === 1 && picked[0] === name ? [] : [name] });

  const replay = useReplay(shown, !pov && mode === "replay");
  // From the map to the video: from the replay's moment when it is showing.
  const play = (key: string) => {
    setScreen("pov");
    setRequest({ key, at: mode === "replay" ? replay.t : undefined, n: (request?.n ?? 0) + 1 });
  };

  return (
    <div className="pro-rounds">
      {maps.length > 1 && (
        <div className="rounds-maps" role="group" aria-label="Map">
          {maps.map((x) => (
            <button key={x.map} type="button" aria-pressed={x.map === m.map} onClick={() => setMapName(x.map)}>
              {mapLabel(x.map)}<span className="n">{pov ? x.rows.filter((r) => r.clip).length : x.rows.length}</span>
            </button>
          ))}
        </div>
      )}
      <p className="subject">
        <b>{pro.name}'s</b> {plural(m.rows.length, "round")} on {mapLabel(m.map)}, from {plural(new Set(m.rows.map((r) => r.demo)).size, "game")}.
        {recorded.length > 0 && <> {plural(recorded.length, "round")} recorded from their point of view.</>}
        {" "}Spawns are numbered north to south on the radar, then west to east.
      </p>

      {recorded.length > 0 && (
        <div className="rounds-screen">
          <Segmented grow={false} value={pov ? "pov" : "map"} onChange={setScreen} options={[
            { value: "map", label: "Map" }, { value: "pov", label: `POV (${recorded.length})` },
          ]} />
        </div>
      )}

      <div className="filters rounds-filters">
        {groups.map((g) => (
          <MultiSelect key={g.key} group={g} value={filters[g.key] ?? []}
            counts={optionCounts(base, groups, filters, g)}
            name={g.key === "demo" ? (v) => labels.get(v) ?? v : undefined}
            onToggle={(v) => setFilters(toggle(filters, g.key, v))} />
        ))}
        {Object.values(filters).some((v) => v && v.length) && (
          <button type="button" className="clear" onClick={() => setFilters({})}>Clear filters</button>
        )}
        <span className="muted rounds-count">{shown.length} of {plural(base.length, pov ? "recorded round" : "round")}</span>
      </div>

      {pov ? (
        <PovPlayer rows={shown} labels={labels} self={pro.steamids} request={request} describe={(r) => describe(r, labels)} />
      ) : (
      <div className="rounds-layout">
        <section className="rounds-card">
          <div className="rounds-ctl">
            <Segmented grow={false} value={mode} onChange={setMode} options={[
              { value: "routes", label: "Routes" }, { value: "heat", label: "Heatmap" }, { value: "replay", label: "Replay" },
            ]} />
            {mode === "heat" && (
              <>
                <Segmented grow={false} value={heat} onChange={setHeat} options={[
                  { value: "time", label: "Time spent" }, { value: "kills", label: "Kills" }, { value: "deaths", label: "Deaths" },
                ]} />
                <span className="heat-key muted">less <i /> more</span>
              </>
            )}
          </div>
          <RoundsMap
            m={m} view={view} rows={shown} atSpawn={atSpawn} picked={picked} sides={filters.side ?? []}
            mode={mode} heat={heat} t={replay.t} trail={replay.trail} focus={focus}
            onHover={setHover} onSpawn={pickSpawn} onPlay={play}
          />
          <p className="rounds-note muted">
            {focusRow ? describe(focusRow, labels) : note(mode, heat, shown, picked)}
            {focusRow?.clip && (
              <button type="button" className="pov-btn watch" onClick={() => play(focusRow.key)}>
                ▶ Watch POV{mode === "replay" ? ` from ${clock(replay.t)}` : ""}
              </button>
            )}
          </p>
        </section>

        <aside className="rounds-side">
          {mode === "replay" && <ReplayControls r={replay} count={shown.length} />}
          <SpawnTable rows={spawnBase} m={m} picked={picked} onPick={pickSpawn} />
          <RoundList rows={shown} labels={labels} focus={focus} pinned={pinned}
            onHover={setHover} onPin={(k) => setPinned(pinned === k ? null : k)} />
        </aside>
      </div>
      )}
    </div>
  );
}

function note(mode: MapMode, heat: HeatMode, shown: Row[], picked: string[]): string {
  const from = picked.length ? ` from ${picked.join(", ")}` : "";
  if (mode === "heat") {
    const what = heat === "time" ? "where they were, every quarter second alive" : heat === "kills" ? "where they stood when they killed" : "where they died";
    return `${shown.length} rounds${from}: ${what}. Brighter is more; the brightest 2% of places all show at full.`;
  }
  if (mode === "replay") return `${shown.length} rounds${from || ", every spawn"}, replayed together from freeze end. Point at a round in the list to pick it out.`;
  if (!picked.length) return "Click a spawn to see the routes taken from it, or point at a round in the list.";
  return `Routes from ${picked.join(", ")}. Red ✕: where they died; ring: alive at round end; white dot: an enemy they killed.`;
}

function describe(r: Row, labels: Map<string, string>): string {
  const kills = r.kills ? `${r.kills} kill${r.kills > 1 ? "s" : ""}${r.openingKill ? " (opening)" : ""}: ${r.weapons.join(", ")}` : "no kill";
  const end = r.died ? `died ${clock(r.deathT)}${r.killedBy ? ` to ${r.killedBy}` : ""}${r.deathWeapon ? ` (${r.deathWeapon})` : ""}` : "alive at round end";
  return `${labels.get(r.demo) ?? r.demo} · round ${r.round} · ${r.side} ${r.spawn} · ${r.buy} vs ${r.vs} · ${kills} · ${end} · ${r.won ? "won" : "lost"}`;
}

/** One filter group as a dropdown of checkboxes, each with the rounds it would leave. */
function MultiSelect({ group, value, counts, name, onToggle }: {
  group: Group; value: string[]; counts: number[]; name?: (v: string) => string; onToggle: (v: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: Event) => {
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => { document.removeEventListener("pointerdown", close); document.removeEventListener("keydown", close); };
  }, [open]);
  const show = name ?? ((v: string) => v);
  const sel = group.values.filter((v) => value.includes(v));
  const joined = sel.map(show).join(group.all ? " + " : ", ");
  return (
    <div className="dd" ref={box}>
      <button type="button" className={`dd-btn${sel.length ? " on" : ""}`} aria-haspopup="true" aria-expanded={open}
        title={sel.length ? `${group.label}: ${joined}` : undefined} onClick={() => setOpen(!open)}>
        <span className="muted">{group.label}</span> {sel.length ? joined : "any"} ▾
      </button>
      {open && (
        <div className="dd-panel">
          {group.all && <div className="dd-note muted">every one ticked must hold</div>}
          {group.values.map((v, i) => (
            <label key={v} className={counts[i] === 0 && !value.includes(v) ? "none" : undefined}>
              <input type="checkbox" checked={value.includes(v)} onChange={() => onToggle(v)} />
              <span>{show(v)}</span>
              <em>{counts[i]}</em>
            </label>
          ))}
        </div>
      )}
    </div>
  );
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

const pct = (a: number, b: number) => (b ? `${Math.round((100 * a) / b)}%` : "–");

/** A line per spawn: how often a round from it opened with their kill, or their death, and was won. */
function SpawnTable({ rows, m, picked, onPick }: { rows: Row[]; m: ReturnType<typeof proRounds>[number]; picked: string[]; onPick: (s: string) => void }) {
  const lines = bySpawn(rows, m.spawns);
  if (!lines.length) return null;
  return (
    <section className="rounds-panel">
      <h3>By spawn</h3>
      <table className="rounds-table">
        <thead>
          <tr><th>Spawn</th><th>Rounds</th><th title="they made the round's first kill">Opening kill</th><th title="they were the round's first death">Opening death</th><th>Won</th><th>Kills/rd</th></tr>
        </thead>
        <tbody>
          {lines.map((l) => (
            <tr key={l.spawn || "all"} className={l.spawn ? `click${picked.includes(l.spawn) ? " on" : ""}` : "all"}
              onClick={l.spawn ? () => onPick(l.spawn) : undefined}>
              <td>{l.spawn ? <><i className="dot" style={{ background: SIDE_COLOR[l.spawn.startsWith("CT") ? "CT" : "T"] }} />{l.spawn}</> : <b>All</b>}</td>
              <td>{l.rounds}</td>
              <td>{pct(l.openingKill, l.rounds)}</td>
              <td>{pct(l.openingDeath, l.rounds)}</td>
              <td>{pct(l.won, l.rounds)}</td>
              <td>{(l.kills / l.rounds).toFixed(2)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

const STRONG = new Set(["opening kill", "opening death", "2k", "3k", "4k", "ace", "POV"]);

function tags(r: Row): string[] {
  const t = [r.buy, `vs ${r.vs}`];
  if (r.openingKill) t.push("opening kill");
  if (r.openingDeath) t.push("opening death");
  if (r.kills === 5) t.push("ace");
  else if (r.kills >= 2) t.push(`${r.kills}k`);
  for (const c of r.classes) t.push(`${c} kill`);
  if (r.saved) t.push("save");
  t.push(r.won ? "won" : "lost");
  if (r.clip) t.push("POV");
  return t;
}

/** The rounds the filters leave. Pointing at one picks its route out on the map; a click keeps it picked. */
function RoundList({ rows, labels, focus, pinned, onHover, onPin }: {
  rows: Row[]; labels: Map<string, string>; focus: string | null; pinned: string | null;
  onHover: (k: string | null) => void; onPin: (k: string) => void;
}) {
  return (
    <section className="rounds-panel">
      <h3>Rounds <span className="muted">{rows.length}</span></h3>
      <ul className="rounds-list">
        {rows.map((r) => (
          <li key={r.key}>
            <button type="button" className={`${r.key === focus ? "hi" : ""}${r.key === pinned ? " pinned" : ""}`}
              aria-pressed={r.key === pinned}
              onPointerEnter={() => onHover(r.key)} onPointerLeave={() => onHover(null)} onClick={() => onPin(r.key)}>
              <span className="l1">
                <b>R{r.round}</b> · <span style={{ color: SIDE_COLOR[r.side] }}>{r.side}</span> {r.spawn}
                <span className="muted"> · {labels.get(r.demo) ?? r.demo}</span>
                <span className="end muted">{r.died ? `died ${clock(r.deathT)}` : "alive"}</span>
              </span>
              <span className="l2">
                {tags(r).map((t) => <span key={t} className={`tag${STRONG.has(t) ? " hi" : ""}`}>{t}</span>)}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

// ---- the replay's clock ----

const SPEEDS = [0.5, 1, 2, 4, 8];

interface ReplayState {
  t: number;
  max: number;
  playing: boolean;
  speed: number;
  trail: Trail;
  set: (t: number) => void;
  toggle: () => void;
  setSpeed: (s: number) => void;
  setTrail: (t: Trail) => void;
}

/** Seconds after freeze end, advancing while playing; space, the arrows and [ ] drive it while the replay shows. */
function useReplay(rows: Row[], on: boolean): ReplayState {
  const max = useMemo(() => rows.reduce((a, r) => Math.max(a, duration(r)), 0), [rows]);
  const [t, setT] = useState(0);
  const tRef = useRef(0);
  tRef.current = t;
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(2);
  const [trail, setTrail] = useState<Trail>("3");
  const clamp = (x: number) => Math.max(0, Math.min(max, x));

  useEffect(() => { if (!on) setPlaying(false); }, [on]);
  useEffect(() => { setT((x) => Math.min(x, max)); }, [max]);

  useEffect(() => {
    if (!playing) return;
    let last = 0, raf = 0;
    const tick = (ts: number) => {
      const dt = last ? (ts - last) / 1000 : 0;
      last = ts;
      const n = Math.min(max, tRef.current + dt * speed);
      tRef.current = n;
      setT(n);
      if (n >= max) setPlaying(false);
      else raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [playing, speed, max]);

  const toggleP = () => {
    if (!playing && t >= max) setT(0); // from the start again, once it has ended
    setPlaying(!playing);
  };

  useEffect(() => {
    if (!on) return;
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (el.closest("input, select, textarea") || e.metaKey || e.ctrlKey || e.altKey) return;
      const j = SPEEDS.indexOf(speed);
      switch (e.key) {
        case " ": e.preventDefault(); toggleP(); break;
        case "ArrowLeft": setPlaying(false); setT((x) => clamp(x - 1)); break;
        case "ArrowRight": setPlaying(false); setT((x) => clamp(x + 1)); break;
        case "[": setSpeed(SPEEDS[Math.max(0, j - 1)]); break;
        case "]": setSpeed(SPEEDS[Math.min(SPEEDS.length - 1, j + 1)]); break;
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });

  return {
    t, max, playing, speed, trail,
    set: (x) => { setPlaying(false); setT(clamp(x)); },
    toggle: toggleP, setSpeed, setTrail,
  };
}

function ReplayControls({ r, count }: { r: ReplayState; count: number }) {
  return (
    <section className="rounds-panel replay-ctl">
      <h3>Replay</h3>
      <div className="row">
        <button type="button" className="play" onClick={r.toggle}>{r.playing ? "❚❚ Pause" : "▶ Play"}</button>
        <span className="time">{Math.floor(r.t / 60)}:{(r.t % 60).toFixed(1).padStart(4, "0")} <span className="muted">after freeze end</span></span>
      </div>
      <input type="range" min={0} max={r.max} step={0.05} value={r.t} aria-label="seconds after freeze end"
        onChange={(e) => r.set(Number(e.target.value))} />
      <div className="row"><span className="muted lbl">Speed</span>
        <Segmented grow={false} value={String(r.speed)} onChange={(v) => r.setSpeed(Number(v))}
          options={SPEEDS.map((s) => ({ value: String(s), label: `${s}×` }))} />
      </div>
      <div className="row"><span className="muted lbl">Trail</span>
        <Segmented grow={false} value={r.trail} onChange={r.setTrail}
          options={[{ value: "3", label: "3 s" }, { value: "full", label: "Full" }]} />
      </div>
      <p className="muted small">{count} rounds · longest {clock(r.max)} · <kbd>space</kbd> play <kbd>←</kbd><kbd>→</kbd> 1 s <kbd>[</kbd><kbd>]</kbd> speed</p>
      <ul className="legend muted small">
        <li><svg viewBox="-9 -9 18 18"><circle r="5" fill={SIDE_COLOR.T} stroke="#fff" strokeWidth="1.5" /></svg>one round, T (CT is blue)</li>
        <li><svg viewBox="-9 -9 18 18"><path d="M-5 -5L5 5M5 -5L-5 5" stroke="#ff5a52" strokeWidth="2" /></svg>where they died</li>
        <li><svg viewBox="-9 -9 18 18"><circle r="5" fill="none" stroke={SIDE_COLOR.T} strokeWidth="1.5" /></svg>alive when the round ended</li>
        <li><svg viewBox="-9 -9 18 18"><circle r="4" fill="#fff" stroke="#111" /></svg>an enemy they killed, from the moment they did</li>
      </ul>
    </section>
  );
}
