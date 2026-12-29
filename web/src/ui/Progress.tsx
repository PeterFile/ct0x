import { t } from "../i18n/ui";
import { memo, useEffect, useId, type ComponentProps, type ReactNode } from "react";
import { motion, useSpring, useTransform } from "motion/react";
import { spring, useReduce } from "./useReduce";
import "./progress.css";

export type ProgressType = "bar" | "segments" | "circle";
export type ProgressTone = "default" | "accent" | "success" | "warning" | "danger";
export type ProgressSize = "sm" | "md" | "lg";
export type ProgressRecovery = "pending" | "restored";

export interface ProgressProps extends Omit<ComponentProps<"div">, "children"> {
  value?: number;
  max?: number;
  type?: ProgressType;
  tone?: ProgressTone;
  size?: ProgressSize;
  indeterminate?: boolean;
  recovery?: ProgressRecovery;
  label?: ReactNode;
  showValue?: boolean;
  valueText?: string;
  segments?: number;
}

const reveal = (share: number) => `inset(0 ${100 - share * 100}% 0 0 round 9999px)`;

const TONES: Record<ProgressTone, string> = {
  default: "var(--series-1, var(--select))",
  accent: "var(--select)",
  success: "var(--success)",
  warning: "var(--warning)",
  danger: "var(--danger)",
};

const LINE: Record<ProgressSize, { track: string; gap: string; label: string; value: string }> = {
  sm: { track: "h-1", gap: "gap-1.5", label: "text-[12px] leading-4", value: "text-[12px]" },
  md: { track: "h-1.5", gap: "gap-2", label: "text-[13px] leading-5", value: "text-[12px]" },
  lg: { track: "h-2", gap: "gap-2.5", label: "text-[14px] leading-5", value: "text-[13px]" },
};

const RING: Record<ProgressSize, { px: number; stroke: number; value: string; label: string }> = {
  sm: { px: 48, stroke: 5, value: "text-[14px]", label: "text-[12px]" },
  md: { px: 64, stroke: 6, value: "text-[14px]", label: "text-[13px]" },
  lg: { px: 80, stroke: 7, value: "text-[16px]", label: "text-[14px]" },
};

export function formatProgressPercent(value: number) {
  const clamped = Math.min(100, Math.max(0, value));
  if (clamped > 0 && clamped < 0.1) return "<0.1%";
  if (clamped > 99.9 && clamped < 100) return ">99.9%";
  return `${Number(clamped.toFixed(1))}%`;
}

export const ProgressPercent = memo(function ProgressPercent({
  value, reduce, animateOnMount = false, className,
}: {
  value: number;
  reduce?: boolean;
  animateOnMount?: boolean;
  className?: string;
}) {
  const preference = useReduce();
  const skip = reduce ?? preference;
  const target = Math.min(100, Math.max(0, value));
  const mv = useSpring(animateOnMount && !skip ? 0 : target, spring);
  useEffect(() => {
    if (skip) mv.jump(target);
    else mv.set(target);
  }, [mv, target, skip]);
  const text = useTransform(mv, formatProgressPercent);
  if (skip) return <span className={className}>{formatProgressPercent(target)}</span>;
  return <motion.span className={className}>{text}</motion.span>;
});

export function ProgressTrack({ percent, tone, size, indeterminate }: {
  percent: number;
  tone: ProgressTone;
  size: ProgressSize;
  indeterminate?: boolean;
}) {
  const reduce = useReduce();
  return (
    <span aria-hidden className={`ui-kit ui-progress-track relative block w-full overflow-hidden rounded-full bg-track ${LINE[size].track}`}>
      {indeterminate ? (
        <motion.span
          key={reduce ? "still" : "sweep"}
          className={`ui-progress-indeterminate absolute inset-y-0 w-2/5 rounded-full ${reduce ? "left-[30%]" : "left-0"}`}
          style={{ background: TONES[tone] }}
          animate={reduce ? { opacity: 0.75 } : { x: ["-100%", "250%"] }}
          transition={reduce ? { duration: 0 } : { duration: 1.3, repeat: Infinity, ease: "easeInOut" }}
        />
      ) : (
        <motion.span
          className="absolute inset-0"
          style={{ background: TONES[tone] }}
          initial={reduce ? false : { clipPath: reveal(0) }}
          animate={{ clipPath: reveal(percent / 100) }}
          transition={reduce ? { duration: 0 } : spring}
        />
      )}
    </span>
  );
}

export function Progress({
  value,
  max = 100,
  type = "bar",
  tone = "default",
  size = "md",
  indeterminate = false,
  recovery,
  label,
  showValue = true,
  valueText,
  segments = 5,
  className = "",
  ...rest
}: ProgressProps) {
  const reduce = useReduce();
  const labelId = useId();
  indeterminate ||= !Number.isFinite(value) || !Number.isFinite(max) || max <= 0;
  const now = indeterminate ? undefined : Math.min(max, Math.max(0, value ?? 0));
  const pct = now === undefined ? 0 : (now / max) * 100;
  const fillTone = recovery === "restored" ? "success" : tone;
  const color = TONES[fillTone];
  const valueNode = showValue && !indeterminate ? valueText ?? <ProgressPercent value={pct} animateOnMount /> : null;
  const enter = reduce ? false : undefined;

  const aria = {
    role: "progressbar",
    "data-type": type,
    "data-size": size,
    "data-tone": tone,
    "data-recovery": recovery,
    "aria-valuemin": 0,
    "aria-valuemax": Number.isFinite(max) && max > 0 ? max : undefined,
    "aria-valuenow": now,
    "aria-valuetext": indeterminate ? undefined : valueText,
    "aria-labelledby": label ? labelId : undefined,
    "aria-label": label ? undefined : t("进度"),
    "aria-busy": indeterminate || undefined,
  } as const;

  if (type === "circle") {
    const r = RING[size];
    const radius = (r.px - r.stroke) / 2;
    const c = r.px / 2;
    return (
      <div {...aria} {...rest} className={`ui-kit ui-progress inline-flex items-center gap-3 ${className}`}>
        <div className="relative shrink-0" style={{ width: r.px, height: r.px }}>
          <svg width={r.px} height={r.px} viewBox={`0 0 ${r.px} ${r.px}`} fill="none" aria-hidden className="absolute inset-0 -rotate-90">
            <circle cx={c} cy={c} r={radius} stroke="var(--track)" strokeWidth={r.stroke} />
            {!indeterminate && pct > 0 && (
              <motion.circle
                cx={c}
                cy={c}
                r={radius}
                stroke={color}
                strokeWidth={r.stroke}
                strokeLinecap="round"
                initial={enter ?? { pathLength: 0 }}
                animate={{ pathLength: pct / 100 }}
                transition={reduce ? { duration: 0 } : spring}
              />
            )}
          </svg>
          {indeterminate && (
            <motion.svg
              key={reduce ? "still" : "spin"}
              width={r.px}
              height={r.px}
              viewBox={`0 0 ${r.px} ${r.px}`}
              fill="none"
              aria-hidden
              className="absolute inset-0"
              animate={reduce ? undefined : { rotate: 360 }}
              transition={{ duration: 1, repeat: Infinity, ease: "linear" }}
            >
              <circle cx={c} cy={c} r={radius} stroke={color} strokeWidth={r.stroke} strokeLinecap="round" pathLength={100} strokeDasharray="25 100" />
            </motion.svg>
          )}
          {valueNode && size !== "sm" && (
            <span className={`absolute inset-0 grid place-items-center font-medium tabular-nums text-fg ${r.value}`}>{valueNode}</span>
          )}
        </div>
        {valueNode && size === "sm" && <span className={`font-medium leading-5 tabular-nums text-fg ${r.value}`}>{valueNode}</span>}
        {label && (
          <span id={labelId} className={`font-medium leading-5 tracking-[-0.003em] text-fg ${r.label}`}>
            {label}
          </span>
        )}
      </div>
    );
  }

  const l = LINE[size];
  return (
    <div {...aria} {...rest} className={`ui-kit ui-progress flex min-w-0 w-full flex-col ${l.gap} ${className}`}>
      {(label || valueNode) && (
        <div className="flex items-baseline justify-between gap-3">
          {label && (
            <span id={labelId} className={`min-w-0 truncate font-medium tracking-[-0.003em] text-fg ${l.label}`}>
              {label}
            </span>
          )}
          {valueNode && <span className={`ml-auto shrink-0 tabular-nums text-fg-muted ${l.value}`}>{valueNode}</span>}
        </div>
      )}

      {type === "segments" ? (
        <div className={`flex w-full gap-1 ${l.track}`}>
          {Array.from({ length: segments }, (_, i) => {
            const fill = Math.min(1, Math.max(0, (pct / 100) * segments - i));
            return (
              <div key={i} className="ui-progress-segment relative h-full min-w-0 flex-1 overflow-hidden rounded-full bg-track">
                {indeterminate ? (
                  <motion.div
                    key={reduce ? "still" : "pulse"}
                    className="ui-progress-segment-pulse absolute inset-0 rounded-full"
                    style={{ background: color }}
                    initial={reduce ? false : { opacity: 0 }}
                    animate={reduce ? { opacity: 0.55 } : { opacity: [0, 1, 0] }}
                    transition={reduce ? { duration: 0 } : { duration: 1.4, repeat: Infinity, ease: "easeInOut", delay: i * 0.14 }}
                  />
                ) : (
                  <motion.div
                    className="absolute inset-0"
                    style={{ background: color }}
                    initial={enter ?? { clipPath: reveal(0) }}
                    animate={{ clipPath: reveal(fill) }}
                    transition={reduce ? { duration: 0 } : { ...spring, delay: i * 0.04 }}
                  />
                )}
              </div>
            );
          })}
        </div>
      ) : (
        <ProgressTrack percent={pct} tone={fillTone} size={size} indeterminate={indeterminate} />
      )}
    </div>
  );
}
