import type { ComponentProps, CSSProperties, ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { Zap } from "lucide-react";
import { fastSpring, spring, useReduce } from "./useReduce";

export type BadgeTone = "neutral" | "accent" | "success" | "warning" | "danger" | "pro";
export type BadgeVariant = "soft" | "outline" | "solid";
export type BadgeSize = "sm" | "md" | "lg";

export interface BadgeProps extends ComponentProps<"span"> {
  tone?: BadgeTone;
  "data-tone"?: BadgeTone | "brand";
  variant?: BadgeVariant;
  size?: BadgeSize;
  dot?: boolean;
  icon?: ReactNode;
  live?: boolean;
}

const hue = (token: string, text: string, solid: string, on: string) =>
  ({
    "--tone": `var(${token})`,
    "--tone-soft": `var(${token}-soft)`,
    "--tone-text": text,
    "--tone-edge": `color-mix(in srgb, var(${token}) 38%, transparent)`,
    "--tone-solid": solid,
    "--tone-on": on,
  }) as CSSProperties;

const mixFg = (token: string, pct: number) => `color-mix(in srgb, var(${token}) ${pct}%, var(--fg))`;

const TONES: Record<BadgeTone, CSSProperties> = {
  neutral: {
    "--tone": "var(--fg-subtle)",
    "--tone-soft": "color-mix(in srgb, var(--fg) 6%, transparent)",
    "--tone-text": "var(--fg-muted)",
    "--tone-edge": "var(--border-soft)",
    "--tone-solid": "var(--inverse)",
    "--tone-on": "var(--inverse-fg)",
  } as CSSProperties,
  accent: hue("--select", "var(--select-text)", "var(--select-text)", "var(--inverse-fg)"),
  success: hue("--success", mixFg("--success", 62), mixFg("--success", 80), "var(--inverse-fg)"),
  warning: hue("--warning", mixFg("--warning", 62), "var(--warning)", "color-mix(in srgb, var(--warning) 25%, black)"),
  danger: hue("--danger", mixFg("--danger", 62), mixFg("--danger", 80), "var(--inverse-fg)"),
  pro: hue("--success", mixFg("--success", 62), mixFg("--success", 80), "var(--inverse-fg)"),
};

const VARIANTS: Record<BadgeVariant, string> = {
  soft: "bg-[var(--tone-soft)]! text-[color:var(--tone-text)]!",
  outline: "bg-surface text-[color:var(--tone-text)] shadow-[inset_0_0_0_1px_var(--tone-edge)]",
  solid: "bg-[var(--tone-solid)] text-[color:var(--tone-on)]",
};

const SIZES: Record<BadgeSize, { box: string; dot: number; icon: string }> = {
  sm: { box: "h-[18px] gap-1 px-1.5 text-[12px] leading-4", dot: 6, icon: "[&_svg]:size-3" },
  md: { box: "h-5 gap-1 px-2 text-[12px] leading-4", dot: 6, icon: "[&_svg]:size-3.5" },
  lg: { box: "h-6 gap-1.5 px-2.5 text-[13px] leading-5", dot: 8, icon: "[&_svg]:size-4" },
};

function BadgeLabel({ children, live, reduce, ref, "data-tone": status }: Pick<BadgeProps, "children" | "live" | "ref" | "data-tone"> & { reduce: boolean }) {
  const present = useIsPresent();
  return <motion.span
    ref={ref}
    className="truncate px-px -mx-px"
    data-tone={status}
    layout={reduce ? false : "position"}
    aria-hidden={!present || live || undefined}
    initial={reduce ? false : { opacity: 0, y: 8 }}
    animate={{ opacity: 1, y: 0 }}
    exit={{ opacity: 0, y: reduce ? 0 : -8 }}
    transition={reduce ? { duration: 0 } : spring}
  >
    {children}
  </motion.span>;
}

export function Badge({
  "data-tone": status, tone = status === "brand" ? "accent" : status ?? "neutral",
  variant = "soft", size = "md", dot = false, icon, live = false, children, className = "", style, ...rest
}: BadgeProps) {
  const reduce = useReduce();
  const s = SIZES[size];
  const lead = icon ?? (tone === "pro" ? <Zap fill="currentColor" strokeWidth={1.5} /> : null);
  const labelKey = typeof children === "string" ? children.replace(/\d+/g, "#") : "label";

  return (
    <motion.span
      {...(rest as ComponentProps<typeof motion.span>)}
      data-tone={status}
      layout={reduce ? false : "size"}
      transition={spring}
      style={{ ...TONES[tone], borderRadius: 9999, ...style }}
      className={`ui-kit ui-badge relative inline-flex max-w-full shrink-0 items-center overflow-hidden whitespace-nowrap rounded-full font-medium tabular-nums transition-[background-color,color,box-shadow] duration-200 ${s.box} ${VARIANTS[variant]} ${className}`}
    >
      {lead ? (
        <span className={`grid shrink-0 place-items-center ${s.icon}`}>{lead}</span>
      ) : dot ? (
        <motion.svg
          key={tone}
          aria-hidden
          layout={reduce ? false : "position"}
          width={s.dot}
          height={s.dot}
          viewBox="0 0 8 8"
          className={`shrink-0 ${variant === "soft" ? "text-[var(--tone)]" : ""}`}
          initial={reduce ? false : { scale: 0.3 }}
          animate={{ scale: 1 }}
          transition={reduce ? { duration: 0 } : fastSpring}
        >
          <circle cx={4} cy={4} r={4} fill="currentColor" />
        </motion.svg>
      ) : null}
      {rest.role === "status" && !live ? children : <AnimatePresence mode="popLayout" initial={false}>
        <BadgeLabel key={labelKey} data-tone={status} reduce={reduce} live={live}>{children}</BadgeLabel>
      </AnimatePresence>}
      {live && (
        <span className="sr-only" role="status" aria-live="polite">
          {children}
        </span>
      )}
    </motion.span>
  );
}
