import { type MouseEventHandler, type ReactNode } from "react";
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

function ActionSpinner({ reduce, size = 16 }: { reduce: boolean; size?: number }) {
  return (
    <svg
      viewBox="0 0 20 20"
      width={size}
      height={size}
      fill="none"
      aria-hidden
      className="shrink-0"
      style={{ animation: reduce ? "none" : "ui-button-turn 0.75s linear infinite" }}
    >
      <circle cx="10" cy="10" r="7.25" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2" />
      <path d="M17.25 10A7.25 7.25 0 0 0 10 2.75" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}

function ActionButton({ action, kind, size, reduce }: { action: EmptyStateAction; kind: "primary" | "secondary"; size: "sm" | "md"; reduce: boolean }) {
  const look =
    kind === "primary"
      ? "bg-inverse text-[var(--inverse-fg)] hover:before:bg-[var(--inverse-fg)]"
      : "bg-surface text-fg shadow-[var(--shadow-btn-secondary)] dark:bg-raised relative after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 hover:before:bg-fg";
  const box = `relative isolate inline-flex max-w-full shrink-0 items-center justify-center gap-1.5 whitespace-normal wrap-anywhere text-center font-medium before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] before:opacity-0 before:transition-opacity aria-busy:cursor-progress [&_svg]:size-4 ${
    size === "sm" ? "min-h-8 rounded-[7px] px-3 py-1.5 text-[13px] leading-[18px]" : "min-h-9 rounded-[7px] px-3.5 py-2 text-[14px] leading-5"
  } ${look} ${focusRing}`;
  const body = (
    <>
      {action.loading ? <ActionSpinner reduce={reduce} /> : action.icon}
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
    : center
      ? size === "sm" ? "flex-col max-w-[360px] gap-1.5" : "flex-col max-w-[440px] gap-2"
      : size === "sm" ? "flex-col gap-1.5" : "flex-col gap-2";
  const heading = compact ? "text-[13px] leading-5 text-fg-muted" :
    `font-medium tracking-[-0.01em] text-fg ${size === "sm" ? "text-[15px] leading-[22px]" : "text-[17px] leading-6"}`;
  const rise = (i: number) =>
    reduce
      ? { initial: false as const, animate: { opacity: 1, y: 0 }, transition: { duration: 0 } }
      : { initial: { opacity: 0, y: 4 }, animate: { opacity: 1, y: 0 }, transition: { duration: 0.2, ease, delay: i * 0.03 } };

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
