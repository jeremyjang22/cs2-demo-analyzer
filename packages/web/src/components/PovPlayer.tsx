import { useEffect, useRef, useState } from "react";
import { loadPayload } from "../payload";
import { keysAt, keysOf, loadKeys, radarAt, roundTime, step, videoTime, type KeyName, type KeysFile } from "../pov";
import { makeProjector, radarImage } from "../radar";
import { clock, type Row } from "../rounds";
import type { Payload } from "../types";
import { SIDE_COLOR } from "./RoundsMap";

/** A request to play one round, from a moment of it (seconds after freeze end), e.g. from the 2D replay. */
export interface PlayRequest {
  key: string;
  at?: number;
  /** Bumped on every request, so asking for the same round twice plays it twice. */
  n: number;
}

interface Props {
  /** The playlist: the rounds the filters leave that have a clip. */
  rows: Row[];
  labels: Map<string, string>;
  /** The pro's accounts: whose dot is theirs on the radar. */
  self: readonly string[];
  request: PlayRequest | null;
  describe: (r: Row) => string;
}

const SPEEDS = [0.25, 0.5, 1, 1.5, 2];
/** One frame of the 60 fps clips. */
const FRAME = 1 / 60;

interface Overlay {
  radar: boolean;
  enemies: boolean;
  follow: boolean;
  large: boolean;
  keys: boolean;
}
const OVERLAY_KEY = "cs2.rounds.overlay";
function readOverlay(): Overlay {
  // Off by default: CS2's own radar is in the footage, and it shows what they saw.
  // The keys are on: nothing in the footage shows them.
  const base = { radar: false, enemies: true, follow: true, large: false, keys: true };
  try {
    return { ...base, ...JSON.parse(localStorage.getItem(OVERLAY_KEY) ?? "{}") };
  } catch {
    return base;
  }
}

/**
 * Their recorded rounds, one after another: the video, the playlist beside it,
 * speed and frame step, and a radar over the video drawn from the game's own
 * tracks on the video's clock.
 */
export default function PovPlayer({ rows, labels, self, request, describe }: Props) {
  const video = useRef<HTMLVideoElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const [key, setKey] = useState<string | null>(null);
  const [auto, setAuto] = useState(false);
  const [rate, setRate] = useState(1);
  const [overlay, setOverlay] = useState<Overlay>(readOverlay);
  const [pos, setPos] = useState(0);
  const startAt = useRef<number | null>(null);

  const index = key ? rows.findIndex((r) => r.key === key) : -1;
  const row = index >= 0 ? rows[index] : null;

  function play(i: number, from?: number) {
    if (i < 0 || i >= rows.length) return;
    startAt.current = from ?? null;
    setKey(rows[i].key);
  }

  // A round asked for from outside (the replay, the map): play it from that moment.
  useEffect(() => {
    if (!request) return;
    const i = rows.findIndex((r) => r.key === request.key);
    if (i >= 0) { setAuto(false); play(i, request.at); }
  }, [request?.n]); // eslint-disable-line react-hooks/exhaustive-deps

  // The round playing: load its clip and start it.
  useEffect(() => {
    const v = video.current;
    if (!v || !row?.clip) return;
    const clip = row.clip;
    v.src = clip.url;
    const onMeta = () => {
      if (startAt.current !== null) v.currentTime = videoTime(clip, startAt.current);
      v.playbackRate = rate;
      void v.play().catch(() => {}); // a browser may refuse to autoplay; the controls are there
    };
    v.addEventListener("loadedmetadata", onMeta, { once: true });
    return () => v.removeEventListener("loadedmetadata", onMeta);
  }, [row?.key]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { if (video.current) video.current.playbackRate = rate; }, [rate]);
  useEffect(() => { localStorage.setItem(OVERLAY_KEY, JSON.stringify(overlay)); }, [overlay]);

  function onEnded() {
    if (!auto) return;
    const next = step(rows, index, 1);
    if (next >= 0) play(next); else setAuto(false);
  }

  function frame(dir: 1 | -1) {
    const v = video.current;
    if (!v) return;
    v.pause();
    v.currentTime = Math.max(0, Math.min(v.duration || 0, v.currentTime + dir * FRAME));
  }

  function speed(dir: 1 | -1) {
    const j = SPEEDS.indexOf(rate);
    setRate(SPEEDS[Math.max(0, Math.min(SPEEDS.length - 1, (j < 0 ? 2 : j) + dir))]);
  }

  // Keys, as on a video site: space, , . for a frame, [ ] for speed.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (el.closest("input, select, textarea") || e.metaKey || e.ctrlKey || e.altKey) return;
      const v = video.current;
      if (!v) return;
      switch (e.key) {
        case " ": e.preventDefault(); if (v.paused) void v.play().catch(() => {}); else v.pause(); break;
        case ",": frame(-1); break;
        case ".": frame(1); break;
        case "[": speed(-1); break;
        case "]": speed(1); break;
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });

  // The game's tracks, for the radar: loaded when a round of it plays.
  const [payload, setPayload] = useState<Payload | null>(null);
  useEffect(() => {
    setPayload(null);
    if (!row || !overlay.radar) return;
    let live = true;
    loadPayload(row.demo).then((p) => { if (live) setPayload(p); }, () => {});
    return () => { live = false; };
  }, [row?.demo, overlay.radar]); // eslint-disable-line react-hooks/exhaustive-deps

  const images = useRadarImages(payload);

  // The game's keys, loaded when a round of it plays: the file is as large
  // as its rounds.json, and only the POV view needs it.
  const [keysFile, setKeysFile] = useState<{ demo: string; file: KeysFile | null } | null>(null);
  useEffect(() => {
    if (!row || !overlay.keys || keysFile?.demo === row.demo) return;
    let live = true;
    const demo = row.demo;
    loadKeys(demo).then((file) => { if (live) setKeysFile({ demo, file }); }, () => { if (live) setKeysFile({ demo, file: null }); });
    return () => { live = false; };
  }, [row?.demo, overlay.keys]); // eslint-disable-line react-hooks/exhaustive-deps
  const keys = row && keysFile?.demo === row.demo && keysFile.file ? keysOf(keysFile.file, self, row.round) : null;
  const [held, setHeld] = useState<{ down: Set<KeyName>; unknown: boolean }>({ down: new Set(), unknown: false });

  // One loop draws the radar and keeps the clock: on the video's own time, so
  // pausing, seeking and frame steps all carry over.
  useEffect(() => {
    let raf = 0;
    let shown = -1;
    let heldSig = "";
    const tick = () => {
      const v = video.current, cv = canvas.current;
      if (v && row?.clip) {
        const sec = roundTime(row.clip, v.currentTime);
        if (Math.abs(sec - shown) >= 0.1) { shown = sec; setPos(sec); }
        if (keys && overlay.keys) {
          const h = keysAt(keys, sec);
          const sig = [...h.down].join() + (h.unknown ? "?" : "");
          if (sig !== heldSig) { heldSig = sig; setHeld(h); } // a render only when a key changes
        }
        if (cv && overlay.radar && payload && payload.map === row.map) {
          drawRadar(cv, payload, images, row.round, sec, self, overlay);
        }
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [row, overlay, payload, images, self, keys]);

  const two = (payload?.sections.length ?? 1) > 1;
  const toggle = (k: keyof Overlay) => setOverlay((o) => ({ ...o, [k]: !o[k] }));

  return (
    <div className="pov-layout">
      <section className="rounds-card pov-card">
        <div className="pov-stage">
          <video ref={video} controls preload="metadata" onEnded={onEnded} />
          <canvas ref={canvas} className={`pov-radar${overlay.large ? " large" : ""}${two ? " two" : ""}`} hidden={!overlay.radar || !row} />
          {row && overlay.keys && keys && <KeysOverlay down={held.down} unknown={held.unknown} source={keys.source} />}
          {!row && <div className="pov-empty muted">Pick a round from the playlist, or play them all.</div>}
        </div>
        <div className="pov-ctl">
          <span className="muted lbl">Speed</span>
          <div className="seg">
            {SPEEDS.map((s) => (
              <button key={s} type="button" aria-pressed={rate === s} onClick={() => setRate(s)}>{s}×</button>
            ))}
          </div>
          <button type="button" className="pov-btn" title="pause and step back a frame (,)" onClick={() => frame(-1)}>◀ Frame</button>
          <button type="button" className="pov-btn" title="pause and step forward a frame (.)" onClick={() => frame(1)}>Frame ▶</button>
          {row && <span className="pov-pos">{clock(pos)} after freeze end</span>}
          <span className="pov-keys muted"><kbd>,</kbd><kbd>.</kbd> frame <kbd>[</kbd><kbd>]</kbd> speed <kbd>space</kbd> play</span>
        </div>
        <div className="pov-ctl">
          <span className="muted lbl">Radar</span>
          <div className="seg">
            {([["radar", "Show", "the whole round's players over the video, from the game's own data"],
              ["enemies", "Enemies", "the other team too: more than they could see"],
              ["follow", "Follow", "centred on them; off shows the whole map"],
              ["large", "Large", "a bigger radar"]] as const).map(([k, label, title]) => (
              <button key={k} type="button" title={title} aria-pressed={overlay[k]} disabled={k !== "radar" && !overlay.radar}
                onClick={() => toggle(k)}>{label}</button>
            ))}
          </div>
        </div>
        <div className="pov-ctl">
          <span className="muted lbl">Keys</span>
          <div className="seg">
            <button type="button" aria-pressed={overlay.keys} onClick={() => toggle("keys")}
              title="the keys they pressed: from the demo when it recorded them, else worked out from their movement">Show</button>
          </div>
          {row && overlay.keys && keysFile?.demo === row.demo && !keys && (
            <span className="muted">no keys for this round: the game was exported before keys were</span>
          )}
        </div>
        <p className="rounds-note">{row ? describe(row) : <span className="muted">{rows.length} recorded rounds the filters leave.</span>}</p>
      </section>

      <aside className="rounds-side">
        <section className="rounds-panel">
          <h3>Playlist <span className="muted">{rows.length}</span></h3>
          <div className="pov-list-ctl">
            <button type="button" className="pov-btn" disabled={!rows.length} onClick={() => { setAuto(true); play(0); }}>▶ Play all</button>
            <button type="button" className="pov-btn" disabled={step(rows, index, -1) < 0} onClick={() => play(step(rows, index, -1))}>◀ Prev</button>
            <button type="button" className="pov-btn" disabled={step(rows, index, 1) < 0} onClick={() => play(step(rows, index, 1))}>Next ▶</button>
            {auto && <span className="muted small">playing them in turn</span>}
          </div>
          <ul className="rounds-list pov-list">
            {rows.map((r, i) => (
              <li key={r.key}>
                <button type="button" className={r.key === key ? "pinned" : undefined} aria-current={r.key === key}
                  onClick={() => { setAuto(false); play(i); }}>
                  <span className="l1">
                    <b>R{r.round}</b> · <span style={{ color: SIDE_COLOR[r.side] }}>{r.side}</span> {r.spawn}
                    <span className="muted"> · {labels.get(r.demo) ?? r.demo}</span>
                    <span className="end muted">{r.clip ? clock(r.clip.dur) : ""}</span>
                  </span>
                  <span className="l2 muted">
                    {r.kills ? `${r.kills} kill${r.kills > 1 ? "s" : ""}` : "no kill"}
                    {r.openingKill ? " · opening kill" : r.openingDeath ? " · opening death" : ""}
                    {" · "}{r.died ? `died ${clock(r.deathT)}` : "alive"} · {r.won ? "won" : "lost"}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      </aside>
    </div>
  );
}

/**
 * The keys held, laid out as on a keyboard and mouse. Recorded and inferred
 * keys are labelled, and inferred ones drawn dashed: an inference must never
 * look like a measurement.
 */
// The proof of concept's overlay, as approved against the footage (#35):
// WASD, Walk / Crouch / Jump, and a mouse whose buttons light. Recorded keys
// carry no caption - they are what the player pressed - and only keys worked
// out from movement say so. Sized in cqw, so it keeps its place on the
// picture however large the player is.
function KeysOverlay({ down, unknown, source }: { down: Set<KeyName>; unknown: boolean; source: "recorded" | "inferred" }) {
  const k = (n: KeyName, label: string) => <div className={`k${down.has(n) ? " down" : ""}`}>{label}</div>;
  const m = (n: KeyName) => `k${down.has(n) ? " down" : ""}`;
  return (
    <div className="pov-keys-overlay" aria-label={source === "inferred" ? "keys worked out from movement" : "keys held"}>
      <div className={`grid${unknown ? " air" : ""}`}>
        <div />{k("w", "W")}<div />
        {k("a", "A")}{k("s", "S")}{k("d", "D")}
      </div>
      <div className="mods">{k("walk", "Walk")}{k("crouch", "Crouch")}{k("jump", "Jump")}</div>
      <svg className="mouse" viewBox="0 0 40 58" aria-label="mouse buttons">
        <path className="body" d="M2 26 H38 V39 A18 18 0 0 1 2 39 Z" />
        <path className={m("left")} d="M19 2.1 A18 18 0 0 0 2 20 V24 H19 Z" />
        <path className={m("right")} d="M21 2.1 A18 18 0 0 1 38 20 V24 H21 Z" />
        <rect className="wheel" x="18.6" y="7" width="2.8" height="9" rx="1.4" />
      </svg>
      {source === "inferred" && <div className="src">keys from movement</div>}
    </div>
  );
}

/** Each floor's radar image of the payload's map, once loaded. */
function useRadarImages(p: Payload | null): HTMLImageElement[] {
  const [imgs, setImgs] = useState<HTMLImageElement[]>([]);
  useEffect(() => {
    setImgs([]);
    if (!p) return;
    const list = p.sections.map((s) => {
      const img = new Image();
      img.src = `${import.meta.env.BASE_URL}radar/${radarImage(p.map, s)}`;
      return img;
    });
    let live = true;
    Promise.all(list.map((i) => i.decode().catch(() => {}))).then(() => { if (live) setImgs(list); });
    return () => { live = false; };
  }, [p]);
  return imgs;
}

const ZOOM = 2.6;

/**
 * The radar at one moment: each floor a panel, side by side; following
 * them, each panel is a window around where they are (or were, on the floor they are not
 * on), else the whole map.
 */
function drawRadar(cv: HTMLCanvasElement, p: Payload, imgs: HTMLImageElement[], round: number, sec: number, self: readonly string[], o: Overlay) {
  const floors = Math.min(2, Math.max(1, p.sections.length));
  const W = Math.round(cv.clientWidth * devicePixelRatio);
  const H = Math.round(W / floors);
  if (!W) return;
  if (cv.width !== W || cv.height !== H) { cv.width = W; cv.height = H; }
  const ctx = cv.getContext("2d");
  if (!ctx) return;
  ctx.clearRect(0, 0, W, H);
  const PW = W / floors;
  const size = p.radar.size;
  const px = makeProjector(p.radar, size);
  const { dots, clouds } = radarAt(p, round, sec, self, o.enemies);
  const me = dots.find((d) => d.self);
  const unit = 1 / p.radar.scale; // world units to radar px

  for (let f = 0; f < floors; f++) {
    ctx.save();
    ctx.beginPath();
    ctx.rect(f * PW, 0, PW, H);
    ctx.clip();
    const k = (PW / size) * (o.follow && me ? ZOOM : 1);
    const cx = o.follow && me ? px.x(me.x) : size / 2, cy = o.follow && me ? px.y(me.y) : size / 2;
    ctx.translate(f * PW + PW / 2 - cx * k, H / 2 - cy * k);
    ctx.scale(k, k);
    const img = imgs[f];
    if (img?.complete) { ctx.globalAlpha = 0.85; ctx.drawImage(img, 0, 0, size, size); ctx.globalAlpha = 1; }
    const lw = 1.2 / k * devicePixelRatio;
    // Utility carries no height, so it is drawn on the top floor only.
    if (f === 0) for (const c of clouds) {
      ctx.beginPath();
      ctx.arc(px.x(c.x), px.y(c.y), c.r * unit, 0, Math.PI * 2);
      ctx.fillStyle = c.kind === "smoke" ? "rgba(200,200,200,0.45)" : "rgba(255,110,30,0.45)";
      ctx.fill();
    }
    for (const d of dots) {
      if (d.f !== f && floors > 1) continue;
      const x = px.x(d.x), y = px.y(d.y), r = (d.self ? 5.5 : 4) / k * devicePixelRatio;
      if (!d.alive) {
        ctx.strokeStyle = "#ff5a52"; ctx.lineWidth = lw * 1.5;
        ctx.beginPath(); ctx.moveTo(x - r, y - r); ctx.lineTo(x + r, y + r); ctx.moveTo(x + r, y - r); ctx.lineTo(x - r, y + r); ctx.stroke();
        continue;
      }
      if (d.self) { // where they are looking: world yaw is counter-clockwise from east, the image's y runs down
        const a = (-d.yaw * Math.PI) / 180, len = r * 4;
        ctx.fillStyle = "rgba(255,255,255,0.25)";
        ctx.beginPath(); ctx.moveTo(x, y); ctx.arc(x, y, len, a - 0.45, a + 0.45); ctx.closePath(); ctx.fill();
      }
      ctx.beginPath(); ctx.arc(x, y, r, 0, Math.PI * 2);
      ctx.fillStyle = SIDE_COLOR[d.side]; ctx.fill();
      ctx.lineWidth = lw * (d.self ? 2 : 1); ctx.strokeStyle = d.self ? "#fff" : "#111"; ctx.stroke();
    }
    ctx.restore();
  }
}
