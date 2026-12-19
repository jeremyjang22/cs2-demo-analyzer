import { useEffect, useRef, useState } from "react";
import { axis, count } from "../format";

export interface Series {
  name: string;
  /** A palette or status color; text never wears it. */
  color: string;
}

export interface Column {
  /** Under the axis, when there is room: "Dec 4", "14:00". */
  label: string;
  /** The tooltip's heading: the full date or hour. */
  title: string;
  /** One value per series, stacked from the baseline in series order. */
  values: number[];
  /** More lines for the tooltip and the table: "p95 120 ms". */
  extra?: string[];
}

/** Palette blue, dark step: one series, so no legend. */
export const BLUE = "#338ced";

const PAD = { left: 40, right: 8, top: 10, bottom: 22 };
const BAR_MAX = 24;
const GAP = 2;
const RADIUS = 4;

/**
 * A column chart over time: one column per day or hour, series stacked.
 * Thin columns capped at 24px with a rounded top, a 2px gap between stacked
 * parts, recessive gridlines on round numbers, a tooltip per column, and the
 * same numbers as a table behind a disclosure - the chart is never the only
 * way to read them.
 */
export default function Columns({ columns, series, height = 170, label }: {
  columns: Column[];
  series: Series[];
  height?: number;
  /** What the chart shows, for a screen reader and the table's caption. */
  label: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(600);
  const [hover, setHover] = useState<number | null>(null);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(240, e.contentRect.width)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const totals = columns.map((c) => c.values.reduce((a, b) => a + b, 0));
  const { top, ticks } = axis(Math.max(0, ...totals));
  const plotW = width - PAD.left - PAD.right;
  const plotH = height - PAD.top - PAD.bottom;
  const band = plotW / Math.max(1, columns.length);
  const barW = Math.max(2, Math.min(BAR_MAX, band * 0.7));
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH;
  // Labels no closer than ~56px apart, always including the last.
  const every = Math.max(1, Math.ceil(56 / band));

  const tip = hover === null ? null : columns[hover];
  const tipX = hover === null ? 0 : PAD.left + band * (hover + 0.5);

  return (
    <figure className="cols">
      {series.length > 1 && (
        <div className="cols-legend">
          {series.map((s) => (
            <span key={s.name}><i style={{ background: s.color }} />{s.name}</span>
          ))}
        </div>
      )}
      <div className="cols-plot" ref={box} onMouseLeave={() => setHover(null)}>
        <svg width={width} height={height} role="img" aria-label={label}>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? "cols-base" : "cols-grid"} />
              <text x={PAD.left - 6} y={y(t)} dy="0.32em" textAnchor="end" className="cols-tick">{count(t)}</text>
            </g>
          ))}
          {columns.map((c, i) => {
            const x = PAD.left + band * i + (band - barW) / 2;
            let base = 0;
            const parts = c.values.map((v, k) => ({ v, k })).filter((p) => p.v > 0);
            return (
              <g key={i} opacity={hover === null || hover === i ? 1 : 0.55}>
                {parts.map(({ v, k }, j) => {
                  const y0 = y(base);
                  base += v;
                  const y1 = y(base);
                  const last = j === parts.length - 1;
                  // A gap below every part but the first, so stacked parts read
                  // as parts.
                  const bottom = j === 0 ? y0 : y0 - GAP;
                  const h = Math.max(0, bottom - y1);
                  if (h <= 0) return null;
                  const r = last ? Math.min(RADIUS, h, barW / 2) : 0;
                  const d = `M${x},${bottom} V${y1 + r} Q${x},${y1} ${x + r},${y1} H${x + barW - r} Q${x + barW},${y1} ${x + barW},${y1 + r} V${bottom} Z`;
                  return <path key={k} d={d} fill={series[k].color} />;
                })}
                {(i % every === 0 || i === columns.length - 1) && (columns.length - 1 - i >= every || i === columns.length - 1) && (
                  <text x={PAD.left + band * (i + 0.5)} y={height - 6} textAnchor="middle" className="cols-tick">{c.label}</text>
                )}
                {/* The whole band is the hover target, not just the thin column. */}
                <rect x={PAD.left + band * i} y={PAD.top} width={band} height={plotH} fill="transparent"
                  onMouseEnter={() => setHover(i)} />
              </g>
            );
          })}
        </svg>
        {tip && (
          <div className="cols-tip" style={{ left: Math.min(Math.max(tipX, 80), width - 80) }}>
            <b>{tip.title}</b>
            {series.map((s, k) => (
              <span key={s.name}><i style={{ background: s.color }} />{s.name} <em>{count(tip.values[k])}</em></span>
            ))}
            {tip.extra?.map((e) => <span key={e} className="muted">{e}</span>)}
          </div>
        )}
      </div>
      <details className="cols-table">
        <summary>Table</summary>
        <div className="table-wrap">
          <table className="demos">
            <caption className="sr-only">{label}</caption>
            <thead>
              <tr>
                <th />
                {series.map((s) => <th key={s.name} className="num">{s.name}</th>)}
                {columns.some((c) => c.extra?.length) && <th />}
              </tr>
            </thead>
            <tbody>
              {columns.map((c, i) => (
                <tr key={i}>
                  <td>{c.title}</td>
                  {c.values.map((v, k) => <td key={k} className="num">{count(v)}</td>)}
                  {c.extra && <td className="muted">{c.extra.join(" · ")}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </figure>
  );
}
