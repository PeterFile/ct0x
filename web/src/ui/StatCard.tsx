import { useEffect, useId, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { AnimatePresence, animate, motion, useInView } from "motion/react";
import { ArrowDownRight, ArrowRight, ArrowUpRight } from "lucide-react";
import { fastSpring, useReduce } from "./useReduce";

export type StatCardDirection = "up" | "down";

export interface StatCardProps {
  label: string;
  value: number;
  format?: (value: number) => string;
  delta?: number;
  deltaLabel?: string;
  goodDirection?: StatCardDirection;
  comparison?: string;
  data?: number[];
  previous?: number[];
  labels?: string[];
  className?: string;
}

const ease = [0.22, 1, 0.36, 1] as const;
const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";
const HEIGHT = 56;
const PREV_OPACITY = 0.6;
const PAD = { top: 7, right: 7, bottom: 7, left: 2 };

type Point = [number, number];
const r2 = (v: number) => Math.round(v * 100) / 100;

const straight = (points: Point[]) => points.map(([x, y], i) => `${i ? "L" : "M"}${r2(x)},${r2(y)}`).join("");
const ink = "var(--series-1)";

function useWidth(fallback: number) {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(fallback);
  useEffect(() => {
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => entry.contentRect.width && setWidth(Math.round(entry.contentRect.width)));
    observer.observe(el);
    return () => observer.disconnect();
  }, [el]);
  return [setEl, width] as const;
}

type StatDefinition = Pick<StatCardProps, "className" | "label"> & {
  as: "definition";
  value: string;
  long?: boolean;
};

const card = "ui-kit flex w-full min-w-0 flex-col rounded-ui-surface bg-surface p-5 shadow-[var(--shadow-card)]";
const caption = "text-[13px] leading-5 text-fg-muted";
const headline = "mt-1 text-[28px] font-medium leading-9 tracking-[-0.02em] text-fg tabular-nums";

export function StatCard(props: StatCardProps | StatDefinition) {
  if ("as" in props) {
    return <div className={`${card} ${props.className ?? ""}`} data-long={props.long || undefined}>
      <dt className={caption}>{props.label}</dt>
      <dd className={headline}>{props.value}</dd>
    </div>;
  }
  return <AnimatedStatCard {...props} />;
}

function AnimatedStatCard({
  label,
  value,
  format = (v) => Math.round(v).toLocaleString("zh-CN"),
  delta,
  deltaLabel,
  goodDirection = "up",
  comparison,
  data = [],
  previous,
  labels,
  className = "",
}: StatCardProps) {
  const uid = useId();
  const reduce = useReduce();
  const [plotRef, measured] = useWidth(0);
  const width = measured || 240;
  const rootRef = useRef<HTMLDivElement>(null);
  const inView = useInView(rootRef, { once: true, amount: 0.4, initial: typeof IntersectionObserver === "undefined" });

  const run = (measured > 0 || typeof ResizeObserver === "undefined") && (inView || reduce);

  const [shown, setShown] = useState(0);
  const from = useRef(0);
  useEffect(() => {
    if (!inView) return;
    const controls = animate(from.current, value, {
      duration: reduce ? 0 : 1,
      ease,
      onUpdate: (v) => {
        from.current = v;
        setShown(v);
      },
    });
    return () => controls.stop();
  }, [inView, value, reduce]);

  const [cursor, setActive] = useState<number | null>(null);
  const n = Math.max(data.length, previous?.length ?? 0);
  const last = Math.max(data.length - 1, 0);
  const active = cursor !== null && cursor < n ? cursor : null;

  const dataKey = data.join(",");
  const [drawn, setDrawn] = useState(data);
  const drawnRef = useRef(data);
  useEffect(() => {
    const from = drawnRef.current;
    const to = dataKey ? dataKey.split(",").map(Number) : [];
    const same = from.length === to.length;
    if (same && from.every((v, i) => v === to[i])) return;
    const controls = animate(0, 1, {
      duration: reduce || !same ? 0 : 1,
      ease,
      onUpdate: (t) => {
        drawnRef.current = same ? from.map((v, i) => v + (to[i] - v) * t) : to;
        setDrawn(drawnRef.current);
      },
    });
    return () => controls.stop();
  }, [dataKey, reduce]);
  const pts = drawn.length === data.length ? drawn : data;

  const [prevShown, setPrevShown] = useState(previous);
  if (previous && previous !== prevShown) setPrevShown(previous);
  const prevDrawn = previous ?? prevShown;

  const all = [...data, ...(previous ?? [])];
  const lo = all.length ? Math.min(...all) : 0;
  const hi = all.length ? Math.max(...all) : 1;
  const comparing = Boolean(previous?.length);
  const [domain, setDomain] = useState({ lo, hi });
  const domainRef = useRef(domain);
  const wasComparing = useRef(comparing);
  useEffect(() => {
    const toggled = wasComparing.current !== comparing;
    const leaving = wasComparing.current && !comparing;
    wasComparing.current = comparing;
    const from = domainRef.current;
    if (from.lo === lo && from.hi === hi) return;

    const controls = animate(0, 1, {
      duration: reduce ? 0 : toggled ? 0.5 : 1,
      delay: reduce || !leaving ? 0 : 0.18,
      ease,
      onUpdate: (t) => {
        domainRef.current = { lo: from.lo + (lo - from.lo) * t, hi: from.hi + (hi - from.hi) * t };
        setDomain(domainRef.current);
      },
    });
    return () => controls.stop();
  }, [lo, hi, comparing, reduce]);

  const span = domain.hi - domain.lo || 1;
  const plotW = Math.max(width - PAD.left - PAD.right, 1);
  const x = (i: number) => PAD.left + (n > 1 ? (i / (n - 1)) * plotW : plotW / 2);
  const y = (v: number) => PAD.top + (1 - (v - domain.lo) / span) * (HEIGHT - PAD.top - PAD.bottom);
  const line = straight(pts.map((v, i) => [x(i), y(v)]));
  const area = data.length > 1 ? `${line}L${r2(x(last))},${HEIGHT}L${r2(x(0))},${HEIGHT}Z` : "";
  const prevLine = prevDrawn ? straight(prevDrawn.map((v, i) => [x(i), y(v)])) : "";

  const dir = delta === undefined ? null : delta > 0 ? "up" : delta < 0 ? "down" : "flat";
  const good = dir === null || dir === "flat" ? null : dir === goodDirection;
  const tone = good === null ? "text-fg-muted" : good ? "text-[var(--success-text)]" : "text-danger-text";
  const Arrow = dir === "up" ? ArrowUpRight : dir === "down" ? ArrowDownRight : ArrowRight;
  const deltaText = deltaLabel ?? (delta === undefined ? "" : `${Math.abs(delta).toFixed(1)}%`);

  const pointText = (i: number) => {
    const name = labels?.[i] ?? `第 ${i + 1} 个点`;
    const now = i < data.length ? format(data[i]) : null;
    const before = previous && i < previous.length ? `上期 ${format(previous[i])}` : null;
    return `${name}，${[now, before].filter(Boolean).join("，")}`;
  };
  const summary =
    data.length > 0
      ? `${label}趋势，${format(data[0])} 至 ${format(data[last])}${previous?.length ? `，上期 ${format(previous[0])} 至 ${format(previous[previous.length - 1])}` : ""}。`
      : label;

  const indexAt = (e: PointerEvent<HTMLDivElement>) => {
    const r = (e.currentTarget.parentElement ?? e.currentTarget).getBoundingClientRect();
    const t = (e.clientX - r.left - PAD.left) / Math.max(r.width - PAD.left - PAD.right, 1);
    return Math.min(n - 1, Math.max(0, Math.round(t * (n - 1))));
  };
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const at = active ?? last;
    const next = e.key === "ArrowRight" ? at + 1 : e.key === "ArrowLeft" ? at - 1 : e.key === "Home" ? 0 : e.key === "End" ? n - 1 : null;
    if (next === null) {
      if (e.key === "Escape") setActive(null);
      return;
    }
    e.preventDefault();
    setActive(Math.min(n - 1, Math.max(0, next)));
  };

  const fade = { opacity: 0 };
  const at = active ?? last;

  return (
    <div ref={rootRef} className={`${card} ${className}`}>
      <p className={`truncate ${caption}`}>{label}</p>
      <p className={headline}>
        <span aria-hidden>{active !== null && active < data.length ? format(data[active]) : format(reduce ? value : shown)}</span>
        <span className="sr-only">{format(value)}</span>
      </p>
      <div className="relative mt-0.5 h-5 text-[13px] leading-5">
        <AnimatePresence initial={false} mode="popLayout">
          {active === null ? (
            <motion.p key="delta" initial={fade} animate={{ opacity: 1 }} exit={fade} transition={reduce ? { duration: 0 } : fastSpring} className="flex items-center gap-1.5 whitespace-nowrap">
              {dir && (
                <span className={`inline-flex items-center gap-0.5 font-medium tabular-nums ${tone}`}>
                  <Arrow size={16} strokeWidth={1.5} aria-hidden />
                  <span className="sr-only">{dir === "up" ? "上升" : dir === "down" ? "下降" : "持平"}</span>
                  {deltaText}
                </span>
              )}
              {comparison && <span className="truncate text-fg-muted">{comparison}</span>}
            </motion.p>
          ) : (
            <motion.p
              key="readout"
              aria-hidden
              initial={fade}
              animate={{ opacity: 1 }}
              exit={fade}
              transition={reduce ? { duration: 0 } : fastSpring}
              className="flex items-center gap-2.5 whitespace-nowrap tabular-nums"
            >
              <span className="truncate font-medium text-fg">{labels?.[active] ?? `第 ${active + 1} 个点`}</span>
              {previous && active < previous.length && (
                <span className="inline-flex items-center gap-1.5 text-fg-muted">
                  <svg width="12" height="2" aria-hidden className="overflow-visible">
                    <line x1="0" y1="1" x2="12" y2="1" stroke="var(--fg-subtle)" strokeOpacity={PREV_OPACITY} strokeWidth="1.5" strokeLinecap="round" />
                  </svg>
                  {format(previous[active])}
                </span>
              )}
            </motion.p>
          )}
        </AnimatePresence>
      </div>

      {n > 0 && (
        <div ref={plotRef} className="relative mt-4 [contain:inline-size]" style={{ height: HEIGHT }}>
          <svg role="img" aria-label={summary} width={measured || "100%"} height={HEIGHT} className="block overflow-visible">
            <defs>
              <linearGradient id={`${uid}-area`} x1="0" x2="0" y1="0" y2="1">
                <stop offset="0%" stopColor={ink} stopOpacity={0.18} />
                <stop offset="100%" stopColor={ink} stopOpacity={0} />
              </linearGradient>
            </defs>
            {area && (
              <motion.path
                d={area}
                fill={`url(#${uid}-area)`}
                initial={reduce ? false : { opacity: 0 }}
                animate={{ opacity: run ? 1 : 0 }}
                transition={reduce ? { duration: 0 } : { duration: 0.6, delay: 0.5 }}
              />
            )}

            {prevLine && (
              <motion.path
                d={prevLine}
                fill="none"
                stroke="var(--fg-subtle)"
                strokeOpacity={PREV_OPACITY}
                strokeWidth={1.5}
                strokeLinecap="round"
                strokeLinejoin="round"
                initial={{ opacity: 0 }}
                animate={{ opacity: previous && run ? 1 : 0 }}
                transition={reduce ? { duration: 0 } : previous ? { duration: 0.4, delay: 0.25 } : { duration: 0.18 }}
                onAnimationComplete={() => {
                  if (!previous) setPrevShown(undefined);
                }}
              />
            )}
            {data.length > 0 && (
              <motion.path
                d={line}
                fill="none"
                stroke={ink}
                strokeWidth={1.5}
                strokeLinecap="round"
                strokeLinejoin="round"
                initial={reduce ? false : { pathLength: 0 }}
                animate={run ? { pathLength: 1 } : { pathLength: 0 }}
                transition={{ duration: reduce ? 0 : 1, ease }}
              />
            )}
            {data.length > 0 && (
              <motion.circle
                cx={x(last)}
                cy={y(pts[last])}
                r={3.5}
                fill="var(--surface)"
                stroke={ink}
                strokeWidth={1.5}
                initial={reduce ? false : { scale: 0 }}
                animate={run ? { scale: 1 } : { scale: 0 }}
                transition={reduce ? { duration: 0 } : { ...fastSpring, delay: 0.85 }}
              />
            )}
            {active !== null && (
              <g aria-hidden>
                <line x1={x(active)} x2={x(active)} y1={0} y2={HEIGHT} stroke="var(--track-strong)" strokeWidth={1} />
                {previous && active < previous.length && (
                  <circle cx={x(active)} cy={y(previous[active])} r={3.5} fill="var(--surface)" stroke="var(--fg-subtle)" strokeWidth={1.5} />
                )}
                {active < data.length && <circle cx={x(active)} cy={y(pts[active])} r={4} fill={ink} stroke="var(--surface)" strokeWidth={2} />}
              </g>
            )}
          </svg>

          <div
            role="slider"
            tabIndex={0}
            aria-label={`${label}，逐点查看`}
            aria-valuemin={0}
            aria-valuemax={n - 1}
            aria-valuenow={at}
            aria-valuetext={pointText(at)}
            aria-describedby={`${uid}-hint`}
            onPointerMove={(e) => setActive(indexAt(e))}
            onPointerDown={(e) => setActive(indexAt(e))}
            onPointerLeave={() => setActive(null)}
            onKeyDown={onKeyDown}
            onFocus={(e) => {
              if (e.currentTarget.matches(":focus-visible")) setActive((a) => a ?? last);
            }}
            onBlur={() => setActive(null)}
            data-focus-ring
            className={`absolute -inset-x-1 -inset-y-1 cursor-crosshair touch-pan-y rounded-ui-control ${focusRing}`}
          />
          <span id={`${uid}-hint`} className="sr-only">
            使用左右方向键逐点查看，按 Home 或 End 跳到首尾，按 Esc 退出预览。
          </span>
        </div>
      )}
    </div>
  );
}
