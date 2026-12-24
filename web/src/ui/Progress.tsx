import { memo, useEffect, useId, useLayoutEffect, useRef, useSyncExternalStore, type ComponentProps, type ReactNode } from "react";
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

const STIFFNESS = 420;
const DAMPING = 34;

const RING: Record<ProgressSize, { px: number; stroke: number }> = {
  sm: { px: 48, stroke: 5 },
  md: { px: 64, stroke: 6 },
  lg: { px: 80, stroke: 7 },
};

function reveal(share: number) {
  const clamped = Math.min(1, Math.max(0, share));
  return `inset(0 ${((1 - clamped) * 100).toFixed(3)}% 0 0 round 9999px)`;
}

function subscribeReducedMotion(onChange: () => void) {
  const query = typeof window !== "undefined" ? window.matchMedia?.("(prefers-reduced-motion: reduce)") : undefined;
  query?.addEventListener?.("change", onChange);
  return () => query?.removeEventListener?.("change", onChange);
}

function getReducedMotion() {
  if (typeof window === "undefined") return false;
  return Boolean(window.matchMedia?.("(prefers-reduced-motion: reduce)").matches);
}

export function useReducedMotionPref() {
  return useSyncExternalStore(subscribeReducedMotion, getReducedMotion, () => false);
}

function runSpring(
  state: { current: { pos: number; vel: number; frame: number; timer: number; last: number } },
  target: number,
  epsilon: number,
  delayMs: number,
  onUpdate: (value: number) => void,
) {
  window.clearTimeout(state.current.timer);
  window.cancelAnimationFrame(state.current.frame);

  const step = (now: number) => {
    const rawDt = state.current.last ? Math.min(Math.max((now - state.current.last) / 1000, 0), 0.1) : 1 / 60;
    state.current.last = now;
    const subSteps = Math.max(1, Math.ceil(rawDt / (1 / 120)));
    const dt = rawDt / subSteps;
    for (let i = 0; i < subSteps; i++) {
      const force = (target - state.current.pos) * STIFFNESS;
      const drag = -state.current.vel * DAMPING;
      state.current.vel += (force + drag) * dt;
      state.current.pos += state.current.vel * dt;
    }

    if (Math.abs(target - state.current.pos) < epsilon && Math.abs(state.current.vel) < epsilon * 2) {
      state.current.pos = target;
      state.current.vel = 0;
      state.current.frame = 0;
      onUpdate(target);
      return;
    }

    onUpdate(state.current.pos);
    state.current.frame = window.requestAnimationFrame(step);
  };

  const launch = () => {
    state.current.last = 0;
    state.current.frame = window.requestAnimationFrame(step);
  };

  if (delayMs > 0) {
    state.current.timer = window.setTimeout(launch, delayMs);
  } else {
    launch();
  }
}

export function formatProgressPercent(value: number) {
  const clamped = Math.min(100, Math.max(0, value));
  if (clamped > 0 && clamped < 0.1) return "<0.1%";
  if (clamped > 99.9 && clamped < 100) return ">99.9%";
  return `${Number(clamped.toFixed(1))}%`;
}

export const ProgressPercent = memo(function ProgressPercent({
  value,
  reduce,
  animateOnMount = false,
  className = "",
}: {
  value: number;
  reduce?: boolean;
  animateOnMount?: boolean;
  className?: string;
}) {
  const pref = useReducedMotionPref();
  const skip = reduce ?? pref;
  const clamped = Math.min(100, Math.max(0, value));
  const spanRef = useRef<HTMLSpanElement>(null);
  const mounted = useRef(false);
  const spring = useRef({ pos: animateOnMount && !skip ? 0 : clamped, vel: 0, frame: 0, timer: 0, last: 0 });

  useEffect(() => {
    const node = spanRef.current;
    if (!node) return;
    if (skip || typeof window === "undefined" || typeof window.requestAnimationFrame !== "function") {
      spring.current.pos = clamped;
      spring.current.vel = 0;
      node.textContent = formatProgressPercent(clamped);
      mounted.current = true;
      return;
    }
    if (!mounted.current && !animateOnMount) {
      mounted.current = true;
      spring.current.pos = clamped;
      node.textContent = formatProgressPercent(clamped);
      return;
    }
    mounted.current = true;
    runSpring(spring, clamped, 0.05, 0, next => {
      if (!spanRef.current) return;
      const bounded = Math.min(100, Math.max(0, next));
      spanRef.current.textContent = Math.abs(next - clamped) < 0.06
        ? formatProgressPercent(clamped)
        : `${Math.round(bounded)}%`;
    });
    return () => {
      window.clearTimeout(spring.current.timer);
      window.cancelAnimationFrame(spring.current.frame);
    };
  }, [clamped, skip, animateOnMount]);

  return <span ref={spanRef} className={className}>{formatProgressPercent(clamped)}</span>;
});

const SpringFill = memo(function SpringFill({
  share,
  delayMs = 0,
  reduce,
}: {
  share: number;
  delayMs?: number;
  reduce: boolean;
}) {
  const target = Math.min(1, Math.max(0, share));
  const ref = useRef<HTMLDivElement>(null);
  const spring = useRef({ pos: reduce ? target : 0, vel: 0, frame: 0, timer: 0, last: 0 });

  useLayoutEffect(() => {
    const node = ref.current;
    if (!node) return;
    if (reduce || typeof window === "undefined" || typeof window.requestAnimationFrame !== "function") {
      spring.current.pos = target;
      spring.current.vel = 0;
      node.style.clipPath = reveal(target);
      return;
    }
    const increasing = target > spring.current.pos;
    runSpring(spring, target, 0.0015, increasing ? delayMs : 0, next => {
      if (ref.current) ref.current.style.clipPath = reveal(next);
    });
    return () => {
      window.clearTimeout(spring.current.timer);
      window.cancelAnimationFrame(spring.current.frame);
    };
  }, [target, delayMs, reduce]);

  return (
    <div
      ref={ref}
      className="ui-progress-fill"
      style={{ clipPath: reveal(reduce ? target : spring.current.pos) }}
    />
  );
});

const SpringCircle = memo(function SpringCircle({
  pct,
  c,
  radius,
  stroke,
  reduce,
}: {
  pct: number;
  c: number;
  radius: number;
  stroke: number;
  reduce: boolean;
}) {
  const circumference = 2 * Math.PI * radius;
  const target = Math.min(1, Math.max(0, pct / 100));
  const ref = useRef<SVGCircleElement>(null);
  const spring = useRef({ pos: reduce ? target : 0, vel: 0, frame: 0, timer: 0, last: 0 });

  useLayoutEffect(() => {
    const node = ref.current;
    if (!node) return;
    if (reduce || typeof window === "undefined" || typeof window.requestAnimationFrame !== "function") {
      spring.current.pos = target;
      spring.current.vel = 0;
      node.style.strokeDashoffset = `${circumference * (1 - target)}`;
      return;
    }
    runSpring(spring, target, 0.0015, 0, next => {
      if (ref.current) {
        const clamped = Math.min(1, Math.max(0, next));
        ref.current.style.strokeDashoffset = `${circumference * (1 - clamped)}`;
      }
    });
    return () => {
      window.clearTimeout(spring.current.timer);
      window.cancelAnimationFrame(spring.current.frame);
    };
  }, [target, circumference, reduce]);

  return (
    <circle
      ref={ref}
      cx={c}
      cy={c}
      r={radius}
      className="ui-progress-ring-stroke"
      strokeWidth={stroke}
      strokeLinecap="round"
      strokeDasharray={circumference}
      strokeDashoffset={circumference * (1 - (reduce ? target : spring.current.pos))}
    />
  );
});

export function Progress({
  value = 0,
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
  const reduce = useReducedMotionPref();
  const labelId = useId();
  const pct = max > 0 ? Math.min(100, Math.max(0, (value / max) * 100)) : 0;
  const valueNode = showValue && !indeterminate ? (valueText ?? <ProgressPercent value={pct} reduce={reduce} animateOnMount />) : null;

  const aria = {
    role: "progressbar",
    "aria-valuemin": 0,
    "aria-valuemax": max,
    "aria-valuenow": indeterminate ? undefined : Math.min(max, Math.max(0, value)),
    "aria-valuetext": indeterminate ? undefined : valueText,
    "aria-labelledby": label ? labelId : undefined,
    "aria-label": label ? undefined : "进度",
    "aria-busy": indeterminate || undefined,
  } as const;

  if (type === "circle") {
    const r = RING[size];
    const radius = (r.px - r.stroke) / 2;
    const c = r.px / 2;
    return (
      <div
        {...aria}
        {...rest}
        data-type="circle"
        data-size={size}
        data-tone={tone}
        data-recovery={recovery}
        className={`ui-progress ui-progress-circle ${className}`.trim()}
      >
        <div className="ui-progress-ring" style={{ width: r.px, height: r.px }}>
          <svg width={r.px} height={r.px} viewBox={`0 0 ${r.px} ${r.px}`} fill="none" aria-hidden="true" className="ui-progress-svg ui-progress-svg-base">
            <circle cx={c} cy={c} r={radius} className="ui-progress-ring-track" strokeWidth={r.stroke} />
            {!indeterminate && pct > 0 && (
              <SpringCircle pct={pct} c={c} radius={radius} stroke={r.stroke} reduce={reduce} />
            )}
          </svg>
          {indeterminate && (
            <svg width={r.px} height={r.px} viewBox={`0 0 ${r.px} ${r.px}`} fill="none" aria-hidden="true" className="ui-progress-svg ui-progress-spin">
              <circle cx={c} cy={c} r={radius} className="ui-progress-ring-stroke" strokeWidth={r.stroke} strokeLinecap="round" pathLength={100} strokeDasharray="25 100" />
            </svg>
          )}
          {valueNode && size !== "sm" && <span className="ui-progress-ring-value">{valueNode}</span>}
        </div>
        {valueNode && size === "sm" && <span className="ui-progress-value">{valueNode}</span>}
        {label && <span id={labelId} className="ui-progress-label">{label}</span>}
      </div>
    );
  }

  return (
    <div
      {...aria}
      {...rest}
      data-type={type}
      data-size={size}
      data-tone={tone}
      data-recovery={recovery}
      className={`ui-progress ui-progress-line ${className}`.trim()}
    >
      {(label || valueNode) && (
        <div className="ui-progress-head">
          {label && <span id={labelId} className="ui-progress-label">{label}</span>}
          {valueNode && <span className="ui-progress-value">{valueNode}</span>}
        </div>
      )}

      {type === "segments" ? (
        <div className="ui-progress-segments">
          {Array.from({ length: segments }, (_, i) => {
            const fill = Math.min(1, Math.max(0, (pct / 100) * segments - i));
            return (
              <div
                key={i}
                className="ui-progress-segment"
                style={{ animationDelay: `${i * 110}ms` }}
              >
                {indeterminate ? (
                  <div
                    className="ui-progress-segment-pulse"
                    style={{ animationDelay: `${i * 140}ms` }}
                  />
                ) : (
                  <SpringFill share={fill} delayMs={i * 40} reduce={reduce} />
                )}
              </div>
            );
          })}
        </div>
      ) : (
        <div className="ui-progress-track">
          {indeterminate ? (
            <div className="ui-progress-indeterminate" />
          ) : (
            <SpringFill share={pct / 100} reduce={reduce} />
          )}
        </div>
      )}
    </div>
  );
}
