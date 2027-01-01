import { t } from "../i18n/ui";
import { type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReduce } from "./useReduce";
import "./chart.css";

type Point = { value: number; breakBefore?: boolean };
type Period = Point & { label: string; caption: string; missing?: boolean };

export interface ChartForecast {
  visible: boolean;
  control: ReactNode;
  label: string;
  endLabel: string;
  points: readonly { value: number; lower: number; upper: number }[];
}

type Periods = {
  variant?: "line" | "bars";
  data: readonly Period[];
  selection: {
    active: number;
    preview: (index?: number) => void;
    select: (index: number) => void;
  };
  forecast?: never;
};

export type ChartProps = {
  "aria-label": string;
  label: ReactNode;
  value: ReactNode;
  description: ReactNode;
  startLabel: string;
  endLabel: string;
  format?: (value: number) => ReactNode;
  className?: string;
} & (Periods | { data: readonly Point[]; selection?: never; forecast?: ChartForecast; variant?: never });

const ink = "var(--series-1)";
const percent = (ratio: number) => ratio * 100 + "%";
const rounded = (value: number) => Math.round(value * 100) / 100;

function PeriodButtons({ data, selection, format, peak, variant }: Periods & { format: (value: number) => ReactNode; peak: number }) {
  const height = (value: number) => peak ? value / peak : 0;
  return <div className="ui-chart-periods">
    {data.map(({ label, caption, value, missing }, index) => {
      const next = data[index + 1];
      const y = percent(1 - height(value));
      return <button key={label} type="button" aria-label={label} data-highlight={index === selection.active}
        onMouseEnter={() => selection.preview(index)} onFocus={() => selection.preview(index)}
        onPointerDown={event => { if (event.pointerType === "touch") selection.preview(index); }}
        onBlur={() => selection.preview()} onClick={() => selection.select(index)}>
        {variant === "bars" ? !missing && <span aria-hidden="true" className="ui-chart-bar" data-zero={value === 0 || undefined}
          style={{ height: percent(height(value)) }} /> : <svg aria-hidden="true">
          {next && !next.breakBefore && <line x1="50%" y1={y} x2="150%" y2={percent(1 - height(next.value))} />}
          <rect x="50%" y={y} width="8" height="8" transform="translate(-4 -4)" />
        </svg>}
        {variant !== "bars" && <span className="ui-chart-period">
          {caption}<strong>{format(value)}</strong><i style={{ width: percent(height(value)) }} />
        </span>}
      </button>;
    })}
  </div>;
}

export function Chart(props: ChartProps) {
  const reduce = useReduce();
  const { data, forecast, selection, format = String } = props;
  if (!data.length) return null;
  const last = data.length - 1;
  const prediction = forecast?.points.length && last > 0 ? forecast : undefined;
  const visible = prediction?.visible;
  const high = data.reduce((best, point, i) => point.value > data[best].value ? i : best, 0);
  const low = data.reduce((best, point, i) => point.value < data[best].value ? i : best, 0);
  const max = data[high].value;
  const min = selection ? 0 : data[low].value;
  const range = max - min || 1;
  const upper = visible ? prediction.points.reduce((v, p) => Math.max(v, p.upper), max) : max;
  const lower = visible ? prediction.points.reduce((v, p) => Math.min(v, p.lower), min) : min;
  const height = upper - lower || 1;
  const share = visible ? last / (last + prediction.points.length) : 1;
  const x = (i: number) => selection ? (i + 0.5) / data.length : last ? i / last : 0.5;
  const y = (v: number) => 1 - (v - lower) / height;
  const point = (i: number, v: number) => rounded(x(i) * 1000) + "," + rounded((1 - (v - min) / range) * 156);
  const end = point(last, data[last].value);
  const line = props.variant === "bars" ? "" : data.map((p, i) => (i && !p.breakBefore ? "L" : "M") + point(i, p.value)).join("");
  const future = (field: "value" | "lower" | "upper") =>
    prediction?.points.map((p, i) => point(last + i + 1, p[field])) ?? [];
  const step = Math.max(1, Math.ceil(last / 14));
  const grid: number[] = [];
  for (let i = last; i > 0; i -= step) grid.push(i);
  for (let i = step; i <= (prediction?.points.length ?? 0); i += step) grid.push(last + i);

  const lowX = x(low) * share;
  const presenceKey = reduce && !visible ? "hidden" : "animated";
  const exit = { opacity: 0 };
  const fade = { duration: reduce ? 0 : 0.2 };
  return <section aria-label={props["aria-label"]} className={`ui-kit ui-chart ${props.className ?? ""}`}
    data-variant={props.variant} data-reduce={reduce || undefined} data-forecast={visible} onMouseLeave={() => selection?.preview()}>
    <div className="ui-chart-heading">
      <div>
        <div>{props.label}</div>
        <div className="ui-chart-value">{props.value}</div>
        <div>{props.description}</div>
      </div>
      {prediction && <div className="ui-chart-control">{prediction.control}</div>}
    </div>
    {prediction && <div className="ui-chart-legend">
      <AnimatePresence key={presenceKey} initial={false}>
        {visible && <motion.span initial={false} exit={exit} transition={fade}>{prediction.label}</motion.span>}
      </AnimatePresence>
    </div>}
    <div className="ui-chart-plot">
      {props.variant !== "bars" && <>
        <div aria-hidden="true" className="ui-chart-grid" style={{ transform: `scaleX(${share})` }}>
          {grid.map(i => <span key={i} style={{ left: percent(x(i)) }} />)}
        </div>
        <div className="ui-chart-drawing" aria-hidden="true">
          <svg viewBox="0 0 1000 156" preserveAspectRatio="none">
            <g className="ui-chart-series" style={{ transform: `translateY(${(upper - max) / height * 156}px) scale(${share}, ${range / height})` }}>
              {!selection && <path fill="none" d={line} stroke={ink} vectorEffect="non-scaling-stroke" />}
              <AnimatePresence key={presenceKey} initial={false}>
                {visible && <motion.g initial={false} exit={exit} transition={reduce ? { duration: 0 } : { delay: 0.03, duration: 0.32 }}>
                  <path fill={ink} fillOpacity={0.14}
                    d={`M${end}L${future("upper").join("L")}L${future("lower").reverse().join("L")}Z`} />
                  <path fill="none" stroke={ink} strokeOpacity={0.8} vectorEffect="non-scaling-stroke"
                    d={`M${end}L${future("value").join("L")}`} />
                </motion.g>}
              </AnimatePresence>
            </g>
          </svg>
          {!selection && data.map((item, i) => (
            <span key={i} className="ui-chart-marker" data-last={i === last || undefined}
              style={{ left: percent(x(i) * share), top: percent(y(item.value)) }} />
          ))}
        </div>
        <div className="ui-chart-extrema" aria-hidden={selection ? true : undefined}>
          <span className="ui-chart-high" data-right={x(high) * share > 0.5}
            style={{ left: percent(x(high) * share), top: percent(y(max)) }}>
            <span className="sr-only">{t("最高值")}</span><span>{format(max)}</span>
          </span>
          {high !== low && <span className="ui-chart-low" data-align={lowX < 0.1 ? "start" : lowX > 0.9 ? "end" : undefined}
            style={{ left: percent(lowX), top: percent(y(data[low].value)) }}>
            <span className="sr-only">{t("最低值")}</span><span>{format(data[low].value)}</span>
          </span>}
        </div>
      </>}
      {props.variant === "bars" && <div className="ui-chart-scale" aria-hidden="true">
        <span>{format(max)}</span>{max > 0 && <span>{format(0)}</span>}
      </div>}
      {props.selection && <PeriodButtons variant={props.variant} data={props.data} selection={props.selection} format={format} peak={max} />}
    </div>
    <div className="ui-chart-axis">
      <span>{props.startLabel}</span>
      <span className="ui-chart-current" style={{ left: percent(share) }}>{props.endLabel}</span>
      <AnimatePresence key={presenceKey} initial={false}>
        {visible && <motion.span initial={false} exit={exit} transition={fade}>{prediction.endLabel}</motion.span>}
      </AnimatePresence>
    </div>
  </section>;
}
