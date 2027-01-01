import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { radarImage } from "../radar";
import {
  floorY, heatGrid, heatPoints, positionAt, runs,
  type HeatMode, type MapRounds, type Pt, type Row, type View,
} from "../rounds";

export type MapMode = "routes" | "heat" | "replay";
export type Trail = "3" | "full";

export const SIDE_COLOR: Record<string, string> = { T: "#eda100", CT: "#3987e5" };
const DEATH = "#ff5a52";

interface Props {
  m: MapRounds;
  view: View;
  /** The rounds the filters leave. */
  rows: Row[];
  /** Rounds at each spawn with every filter but Spawn: how big each spawn's dot is. */
  atSpawn: Map<string, number>;
  /** The spawns picked, and the sides the filters allow. */
  picked: string[];
  sides: string[];
  mode: MapMode;
  heat: HeatMode;
  /** The replay's moment, in seconds after freeze end, and its trail. */
  t: number;
  trail: Trail;
  /** The round pointed at or picked in the list: drawn over the rest. */
  focus: string | null;
  onHover: (key: string | null) => void;
  onSpawn: (name: string) => void;
  /** A click on the route of a round with a recorded POV: watch it. */
  onPlay?: (key: string) => void;
}

/** [x, y, h] of the part of the view showing: zoom and pan keep the view's shape. */
type Cur = [number, number, number];

/**
 * One map: its radar (every floor, stacked), the spawns sized by the rounds
 * that started there, and over it the routes from the spawns picked, a
 * heatmap, or the replay. Scroll zooms about the cursor, drag pans,
 * double-click goes back to the whole view.
 */
export default function RoundsMap(props: Props) {
  const { m, view: v, rows, mode, focus } = props;
  const asp = v.w / v.h;
  const svg = useRef<SVGSVGElement>(null);
  const [cur, setCur] = useState<Cur>([v.x, v.y, v.h]);
  useEffect(() => setCur([v.x, v.y, v.h]), [v]);

  // A wheel listener has to be non-passive to stop the page scrolling, which
  // React's onWheel cannot be.
  const curRef = useRef(cur);
  curRef.current = cur;
  useEffect(() => {
    const el = svg.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const [x, y, h] = curRef.current;
      const b = el.getBoundingClientRect(), fx = (e.clientX - b.left) / b.width, fy = (e.clientY - b.top) / b.height;
      const mx = x + fx * h * asp, my = y + fy * h; // the point under the cursor...
      const nh = clampH(h * Math.exp(e.deltaY * (e.deltaMode ? 0.05 : 0.0015)), v);
      setCur(clampCur([mx - fx * nh * asp, my - fy * nh, nh], v, asp)); // ...stays under it
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [v, asp]);

  const drag = useRef<{ x: number; y: number; cur: Cur; moved: boolean } | null>(null);
  const [panning, setPanning] = useState(false);
  function onPointerDown(e: React.PointerEvent) {
    if (e.button !== 0) return;
    drag.current = { x: e.clientX, y: e.clientY, cur, moved: false };
  }
  function onPointerMove(e: React.PointerEvent) {
    const d = drag.current;
    if (!d || !svg.current) return;
    const dx = e.clientX - d.x, dy = e.clientY - d.y;
    if (!d.moved && Math.hypot(dx, dy) < 4) return; // a click, so far
    if (!d.moved) { d.moved = true; setPanning(true); svg.current.setPointerCapture(e.pointerId); }
    const k = (d.cur[2] * asp) / svg.current.getBoundingClientRect().width;
    setCur(clampCur([d.cur[0] - dx * k, d.cur[1] - dy * k, d.cur[2]], v, asp));
  }
  function onPointerUp() {
    // The click that ends a drag must not pick a spawn.
    if (drag.current?.moved) {
      const stop = (e: Event) => { e.stopPropagation(); e.preventDefault(); };
      window.addEventListener("click", stop, { capture: true, once: true });
      setTimeout(() => window.removeEventListener("click", stop, { capture: true }), 0);
    }
    drag.current = null;
    setPanning(false);
  }

  // Marks and lines keep their size on screen whatever the zoom.
  const u = (cur[2] * asp) / 300;
  const zoomed = cur[2] < v.h - 1e-6;

  const heatUrl = useHeat(mode === "heat" ? rows : null, props.heat, v);

  const routeRows = mode === "heat" ? [] : rows.filter((r) =>
    r.path.length > 0 && ((props.picked.length > 0 && props.picked.includes(r.spawn)) || r.key === focus));

  return (
    <svg
      ref={svg}
      className={`rounds-map${zoomed ? " zoomed" : ""}${panning ? " panning" : ""}`}
      viewBox={`${cur[0]} ${cur[1]} ${cur[2] * asp} ${cur[2]}`}
      // As wide as the card, but never taller than the window: a tall
      // two-floor map is narrower instead.
      style={{ aspectRatio: asp, width: `min(100%, calc((100vh - 170px) * ${asp.toFixed(4)}))` }}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerUp}
      onDoubleClick={(e) => { e.preventDefault(); setCur([v.x, v.y, v.h]); }}
      role="img"
      aria-label={`${m.map}: ${rows.length} rounds`}
    >
      <defs>
        {m.sections.map((_, i) => (
          <clipPath key={i} id={`floor-${m.map}-${i}`}>
            <rect x={v.x} y={v.y + i * v.dy} width={v.w} height={v.panel} />
          </clipPath>
        ))}
      </defs>
      {m.sections.map((s, i) => (
        <image
          key={s}
          href={`${import.meta.env.BASE_URL}radar/${radarImage(m.map, s)}`}
          x={0} y={i * v.dy} width={m.radar.size} height={m.radar.size}
          clipPath={v.floors > 1 ? `url(#floor-${m.map}-${i})` : undefined}
          opacity={0.6}
        />
      ))}
      {heatUrl && (
        <image href={heatUrl} x={v.x} y={v.y} width={v.w} height={v.h} preserveAspectRatio="none" pointerEvents="none" />
      )}
      {v.floors > 1 && m.sections.map((s, i) => (
        <text key={s} className="floor-label" x={v.x + u * 3} y={v.y + i * v.dy + u * 7} fontSize={u * 5} strokeWidth={u * 0.8}>
          {i === 0 ? "Upper floor" : i === v.floors - 1 ? "Lower floor" : s}
        </text>
      ))}

      <g>
        {routeRows.map((r) => (
          <Route key={r.key} r={r} v={v} u={u} faint={mode === "replay"} focus={focus} marks={mode === "routes"} onHover={props.onHover} onPlay={props.onPlay} />
        ))}
      </g>

      {m.spawns.filter((s) => props.sides.length === 0 || props.sides.includes(s.side)).map((s) => {
        const n = props.atSpawn.get(s.name) ?? 0, on = props.picked.includes(s.name);
        const rad = u * (1.4 + 0.55 * Math.sqrt(n));
        return (
          <g
            key={s.name}
            className={`spawn${on ? " on" : ""}${props.picked.length && !on ? " dim" : ""}`}
            onClick={() => props.onSpawn(s.name)}
          >
            <title>{`${s.name}: ${n} round${n === 1 ? "" : "s"}`}</title>
            <circle cx={s.x} cy={s.y} r={rad} fill={n ? SIDE_COLOR[s.side] : "#666"} strokeWidth={u * (on ? 0.7 : 0.35)} />
            {/* spawns sit a few units apart, so only the picked ones are named */}
            {on && <text x={s.x} y={s.y - rad - u * 0.8} fontSize={u * 4.5} strokeWidth={u * 0.8}>{s.name}</text>}
          </g>
        );
      })}

      {mode === "replay" && <Replay rows={rows} v={v} u={(cur[2] * Math.max(asp, 1)) / 300} t={props.t} trail={props.trail} focus={focus} />}
    </svg>
  );
}

function clampH(h: number, v: View): number {
  return Math.min(v.h, Math.max(v.h / 8, h));
}

/** Stay inside the home view: there is nothing to see beyond it. */
function clampCur([x, y, h]: Cur, v: View, asp: number): Cur {
  return [
    Math.min(v.x + (v.h - h) * asp, Math.max(v.x, x)),
    Math.min(v.y + v.h - h, Math.max(v.y, y)),
    h,
  ];
}

const pts = (v: View, run: Pt[]) => run.map((p) => `${p.x.toFixed(1)},${floorY(v, p).toFixed(1)}`).join(" ");

function Cross({ p, v, d, w }: { p: Pt; v: View; d: number; w: number }) {
  const x = p.x, y = floorY(v, p);
  return <path d={`M${x - d} ${y - d}L${x + d} ${y + d}M${x + d} ${y - d}L${x - d} ${y + d}`} stroke={DEATH} strokeWidth={w} pointerEvents="none" />;
}

/** One round's route: where they went, where they fell or ended alive, and whom they killed from where. */
function Route({ r, v, u, faint, focus, marks, onHover, onPlay }: {
  r: Row; v: View; u: number; faint: boolean; focus: string | null; marks: boolean; onHover: (key: string | null) => void;
  onPlay?: (key: string) => void;
}) {
  const play = r.clip && onPlay ? () => onPlay(r.key) : undefined;
  const c = SIDE_COLOR[r.side] ?? "#aaa";
  const parts = runs(r.path);
  const end = r.path[r.path.length - 1];
  const cls = `route${focus ? (r.key === focus ? " hi" : " dim") : ""}`;
  return (
    <g className={cls}>
      {parts.map((run, i) => (
        <polyline key={i} className="line" points={pts(v, run)} stroke={c} strokeWidth={u * 0.7} opacity={faint ? 0.3 : 0.75} />
      ))}
      {marks && (r.died
        ? <Cross p={r.deathAt ?? end} v={v} d={u * 1.6} w={u * 0.7} />
        : <circle cx={end.x} cy={floorY(v, end)} r={u * 1.3} fill="none" stroke={c} strokeWidth={u * 0.6} pointerEvents="none" />)}
      {marks && r.killMarks.map((k, i) => (
        <g key={i} pointerEvents="none">
          {/* across floors a line would cross the gap between the panels */}
          {k.from.f === k.to.f && (
            <line x1={k.from.x} y1={floorY(v, k.from)} x2={k.to.x} y2={floorY(v, k.to)}
              stroke="#fff" strokeWidth={u * 0.35} strokeDasharray={`${u} ${u * 0.8}`} opacity={0.8} />
          )}
          <circle cx={k.to.x} cy={floorY(v, k.to)} r={u * 1.1} fill="#fff" stroke="#111" strokeWidth={u * 0.3} />
        </g>
      ))}
      {/* a wide invisible line over each stretch, so the route is easy to point at */}
      {parts.map((run, i) => (
        <polyline key={`hit${i}`} className={`hit${play ? " play" : ""}`} points={pts(v, run)} strokeWidth={u * 3}
          onPointerEnter={() => onHover(r.key)} onPointerLeave={() => onHover(null)} onClick={play}>
          {play && <title>Watch this round from their point of view</title>}
        </polyline>
      ))}
    </g>
  );
}

/**
 * Every round the filters leave, from freeze end at once: time is seconds
 * after freeze end, the same moment in every round, so the dots leave their
 * spawns together and the map shows where they go from each, and when.
 */
function Replay({ rows, v, u, t, trail, focus }: { rows: Row[]; v: View; u: number; t: number; trail: Trail; focus: string | null }) {
  const out: ReactNode[] = [];
  for (const r of rows) {
    const at = positionAt(r, t);
    if (!at) continue;
    const c = SIDE_COLOR[r.side] ?? "#aaa";
    // the trail: the last three seconds, or all of it
    const first = trail === "full" ? 0 : Math.max(0, Math.floor((t - 3) * r.hz - r.from));
    const trailPts = [...r.path.slice(first, at.i + 1), at.p];
    const kids: ReactNode[] = runs(trailPts).filter((run) => run.length > 1).map((run, i) => (
      <polyline key={i} points={pts(v, run)} stroke={c} strokeWidth={u * (trail === "full" ? 0.45 : 0.7)} opacity={trail === "full" ? 0.55 : 0.9} />
    ));
    r.killMarks.forEach((k, i) => {
      if (k.t > t) return; // each kill from the moment it happened
      if (t - k.t < 1.5 && k.from.f === k.to.f) { // the shot, briefly
        kids.push(<line key={`s${i}`} x1={k.from.x} y1={floorY(v, k.from)} x2={k.to.x} y2={floorY(v, k.to)}
          stroke="#fff" strokeWidth={u * 0.4} opacity={1 - (t - k.t) / 1.5} />);
      }
      kids.push(<circle key={`k${i}`} cx={k.to.x} cy={floorY(v, k.to)} r={u * 0.9} fill="#fff" stroke="#111" strokeWidth={u * 0.25} />);
    });
    const x = at.p.x, y = floorY(v, at.p);
    if (at.over && r.died) kids.push(<Cross key="x" p={at.p} v={v} d={u * 1.3} w={u * 0.6} />);
    else if (at.over) kids.push(<circle key="o" cx={x} cy={y} r={u * 1.2} fill="none" stroke={c} strokeWidth={u * 0.5} />);
    else kids.push(<circle key="o" cx={x} cy={y} r={u * 1.5} fill={c} stroke="#fff" strokeWidth={u * 0.45} />);
    out.push(<g key={r.key} opacity={focus && focus !== r.key ? 0.25 : 1}>{kids}</g>);
  }
  return <g className="replay" pointerEvents="none">{out}</g>;
}

/**
 * The heatmap as an image over the home view: built once per set of rounds
 * and mode, so zooming and panning only move it. One hue, dim to bright.
 */
function useHeat(rows: Row[] | null, mode: HeatMode, v: View): string | null {
  return useMemo(() => {
    if (!rows) return null;
    const { nx, ny, cells } = heatGrid(heatPoints(rows, mode, v), v, 320, mode === "time" ? 2.2 : 4.5);
    const cv = document.createElement("canvas");
    cv.width = nx; cv.height = ny;
    const ctx = cv.getContext("2d");
    if (!ctx) return null;
    const img = ctx.createImageData(nx, ny);
    for (let i = 0; i < cells.length; i++) {
      const a = Math.min(1, cells[i]);
      if (a < 0.03) continue;
      // amber rising to a pale highlight
      img.data[4 * i] = 255;
      img.data[4 * i + 1] = Math.round(140 + 96 * a * a);
      img.data[4 * i + 2] = Math.round(20 + 170 * a * a * a);
      img.data[4 * i + 3] = Math.round(255 * (0.12 + 0.83 * a));
    }
    ctx.putImageData(img, 0, 0);
    return cv.toDataURL();
  }, [rows, mode, v]);
}
