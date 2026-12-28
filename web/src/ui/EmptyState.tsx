import { useId, type MouseEventHandler, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReduce } from "./useReduce";
import "./notices.css";

export type EmptyStateVariant = "first-use" | "no-results" | "error";

export interface EmptyStateAction {
  label: string;
  onClick?: MouseEventHandler<HTMLElement>;
  href?: string;
  icon?: ReactNode;
  loading?: boolean;
}

export interface EmptyStateProps {
  announce?: boolean;
  compact?: boolean;
  icon?: ReactNode;
  variant?: EmptyStateVariant;
  meta?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  primaryAction?: EmptyStateAction;
  secondaryAction?: EmptyStateAction;
  align?: "center" | "start";
  headingAs?: "h2" | "h3" | "h4" | "p";
  size?: "sm" | "md";
  children?: ReactNode;
  className?: string;
}

const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";
const ease = [0.22, 1, 0.36, 1] as const;

const AI_DOTS = [1.5, 5.75, 10, 14.25, 18.5];
const AI_GROUPS: [number, number][][] = [
  [[0, 2], [1, 1], [1, 3], [2, 0], [2, 4], [3, 1], [3, 3], [4, 2]],
  [[0, 0], [1, 1], [3, 3], [4, 4], [0, 4], [1, 3], [3, 1], [4, 0]],
  [[1, 1], [1, 2], [1, 3], [2, 1], [2, 3], [3, 1], [3, 2], [3, 3]],
  [[0, 2], [1, 2], [3, 2], [4, 2], [2, 0], [2, 1], [2, 3], [2, 4]],
];
const AI_KEYFRAMES =
  "@keyframes ai-loader-0{0%,17.5%{opacity:1}25%,92.5%{opacity:0}100%{opacity:1}}@keyframes ai-loader-1{0%,17.5%{opacity:0}25%,42.5%{opacity:1}50%,100%{opacity:0}}@keyframes ai-loader-2{0%,42.5%{opacity:0}50%,67.5%{opacity:1}75%,100%{opacity:0}}@keyframes ai-loader-3{0%,67.5%{opacity:0}75%,92.5%{opacity:1}100%{opacity:0}}";
function AiLoader({ reduce, size = 16 }: { reduce: boolean; size?: number }) {
  const gid = `${useId().replace(/[^\w-]/g, "")}-ai`;
  return (
    <svg aria-hidden width={size} height={size} viewBox="0 0 20 20" className="shrink-0">
      <defs>
        <linearGradient className="empty-loader" id={gid} x1="0" y1="0" x2="20" y2="20" gradientUnits="userSpaceOnUse">
          <stop />
          <stop offset="1" />
        </linearGradient>
      </defs>
      {!reduce && <style>{AI_KEYFRAMES}</style>}
      <g fill="currentColor" className="opacity-[0.12] dark:opacity-10">
        {AI_DOTS.flatMap((y) => AI_DOTS.map((x) => <circle key={`${x}-${y}`} cx={x} cy={y} r={1.5} />))}
      </g>
      {AI_GROUPS.map((g, i) => (
        <g key={i} fill={`url(#${gid})`} opacity={i ? 0 : 1} style={reduce ? undefined : { animation: `ai-loader-${i} 0.8s linear infinite` }}>
          {g.map(([r, c]) => (
            <circle key={`${r}-${c}`} cx={AI_DOTS[c]} cy={AI_DOTS[r]} r={1.5} />
          ))}
        </g>
      ))}
      <circle cx={10} cy={10} r={1.5} fill={`url(#${gid})`} />
    </svg>
  );
}

function ActionButton({ action, kind, size, reduce }: { action: EmptyStateAction; kind: "primary" | "secondary"; size: "sm" | "md"; reduce: boolean }) {
  const look =
    kind === "primary"
      ? "bg-[image:var(--grad-primary)] text-[var(--inverse-fg)] shadow-[var(--shadow-btn-primary)] hover:before:bg-[var(--inverse-fg)]"
      : "bg-surface text-fg shadow-[var(--shadow-btn-secondary)] dark:bg-raised relative after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 hover:before:bg-fg";
  const box = `relative isolate inline-flex max-w-full shrink-0 items-center justify-center gap-1.5 whitespace-normal wrap-anywhere text-center font-medium before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] before:opacity-0 before:transition-opacity aria-busy:cursor-progress [&_svg]:size-4 ${
    size === "sm" ? "min-h-8 rounded-[16px] px-3 py-1.5 text-[13px] leading-[18px]" : "min-h-9 rounded-[18px] px-3.5 py-2 text-[14px] leading-5"
  } ${look} ${focusRing}`;
  const body = (
    <>
      {action.loading ? <AiLoader reduce={reduce} /> : action.icon}
      {action.label}
    </>
  );
  const quiet = reduce || action.loading;
  const tap = { whileTap: { scale: quiet ? 1 : 0.97 }, transition: quiet ? { duration: 0 } : undefined };
  if (action.href)
    return (
      <motion.a href={action.loading ? undefined : action.href} aria-disabled={action.loading} {...tap} onClick={action.loading ? undefined : action.onClick} aria-busy={action.loading || undefined} className={box}>
        {body}
      </motion.a>
    );
  return (
    <motion.button type="button" disabled={action.loading} {...tap} onClick={action.onClick} aria-busy={action.loading || undefined} className={box}>
      {body}
    </motion.button>
  );
}

export function EmptyState({
  announce = true,
  compact = false,
  icon,
  variant = "first-use",
  meta,
  title,
  description,
  primaryAction,
  secondaryAction,
  align = compact ? "start" : "center",
  headingAs: Heading = compact ? "p" : "h3",
  size = compact ? "sm" : "md",
  children,
  className = "",
}: EmptyStateProps) {
  const reduce = useReduce();
  const center = align === "center";
  const error = variant === "error";
  const inline = compact && (primaryAction || secondaryAction);
  const layout = compact
    ? `${inline ? "flex-wrap" : "flex-col"} gap-2 ${center ? "py-3" : "py-1"}`
    : size === "sm" ? "flex-col max-w-[320px] gap-1.5" : "flex-col max-w-[400px] gap-2";
  const heading = compact ? "text-[13px] leading-5 text-fg-muted" :
    `font-medium tracking-[-0.01em] text-fg ${size === "sm" ? "text-[15px] leading-[22px]" : "text-[17px] leading-6"}`;
  const rise = (i: number) =>
    reduce
      ? { initial: false as const, animate: { opacity: 1, y: 0, filter: "blur(0px)" }, transition: { duration: 0 } }
      : { initial: { opacity: 0, y: 8, filter: "blur(4px)" }, animate: { opacity: 1, y: 0, filter: "blur(0px)" }, transition: { duration: 0.42, ease, delay: i * 0.06 } };

  return (
    <div
      role={announce ? (error ? "alert" : "status") : undefined}
      className={`ui-kit flex w-full min-w-0 wrap-anywhere ${center ? "items-center text-center" : inline ? "items-center text-left" : "items-start text-left"} ${layout} ${className}`}
    >
      <AnimatePresence initial={false} mode="popLayout">
        {meta && (
          <motion.span
            key={`meta-${variant}`}
            {...rise(0)}
            exit={{ opacity: 0 }}
            className={`mb-1.5 inline-flex h-6 max-w-full items-center gap-1.5 rounded-full px-2.5 text-[12px] font-medium leading-4 tabular-nums ${
              error ? "bg-danger-soft text-danger-text" : "bg-muted text-fg-muted"
            }`}
          >
            <span className="truncate">{meta}</span>
          </motion.span>
        )}
      </AnimatePresence>
      {icon && <motion.span {...rise(0)} className="text-fg-muted">{icon}</motion.span>}
      <motion.div {...rise(1)} className="max-w-full">
        <Heading className={heading}>{title}</Heading>
      </motion.div>
      {description && (
        <motion.p {...rise(2)} className={`text-pretty text-fg-muted ${size === "sm" ? "text-[13px] leading-5" : "text-[14px] leading-[22px]"}`}>
          {description}
        </motion.p>
      )}
      {(primaryAction || secondaryAction) && (
        <motion.div {...rise(3)} className={`flex max-w-full flex-wrap items-center gap-2 ${compact ? "" : size === "sm" ? "pt-2.5" : "pt-3.5"} ${center ? "justify-center" : ""}`}>
          {primaryAction && <ActionButton action={primaryAction} kind="primary" size={size} reduce={reduce} />}
          {secondaryAction && <ActionButton action={secondaryAction} kind="secondary" size={size} reduce={reduce} />}
        </motion.div>
      )}
      {children && (
        <motion.div {...rise(4)} className={`pt-2 text-[13px] leading-5 text-fg-muted ${center ? "" : "self-stretch"}`}>
          {children}
        </motion.div>
      )}
    </div>
  );
}
