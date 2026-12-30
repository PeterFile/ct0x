import { useImperativeHandle, useRef, type ComponentProps, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { spring, useReduce } from "./useReduce";

export type ButtonVariant = "primary" | "secondary" | "outline" | "ghost" | "destructive" | "link" | "icon";
export type ButtonSize = "xs" | "sm" | "md" | "lg" | "xl";
export type ButtonShape = "pill" | "rounded";

type NativeButton = Omit<ComponentProps<"button">, "onAnimationStart" | "onAnimationEnd" | "onDrag" | "onDragStart" | "onDragEnd">;

export type ButtonProps = NativeButton & {
  size?: ButtonSize;
  shape?: ButtonShape;
  loading?: boolean;
  leadingIcon?: ReactNode;
  trailingIcon?: ReactNode;
  shortcut?: string[];
} & (
  | { variant?: Exclude<ButtonVariant, "icon"> }
  | { variant: ButtonVariant; "aria-label": string }
  | { variant: ButtonVariant; "aria-labelledby": string }
);

const SIZES: Record<ButtonSize, { box: string; round: string; icon: string; key: string; end: string }> = {
  xs: { box: "h-7 gap-1 px-2.5 text-[12px] leading-4", round: "rounded-ui-sm", icon: "[&_svg]:size-4", key: "h-[18px] min-w-[18px] rounded-ui-xs", end: "-mr-[5px]" },
  sm: { box: "h-8 gap-1.5 px-3 text-[13px] leading-[18px]", round: "rounded-ui-control", icon: "[&_svg]:size-4", key: "h-[18px] min-w-[18px] rounded-ui-xs", end: "-mr-[5px]" },
  md: { box: "h-9 gap-2 px-3.5 text-[14px] leading-5", round: "rounded-ui-control", icon: "[&_svg]:size-5", key: "h-5 min-w-5 rounded-ui-xs", end: "-mr-1.5" },
  lg: { box: "h-10 gap-2 px-4 text-[15px] leading-5", round: "rounded-ui-control", icon: "[&_svg]:size-5", key: "h-5 min-w-5 rounded-ui-xs", end: "-mr-1.5" },
  xl: { box: "h-12 gap-2 px-5 text-[16px] leading-6", round: "rounded-ui-card", icon: "[&_svg]:size-5", key: "h-[22px] min-w-[22px] rounded-ui-sm", end: "-mr-[7px]" },
};

const VARIANTS: Record<ButtonVariant, string> = {
  link: "button-link",
  icon: "icon-button",
  primary:
    "bg-inverse text-inverse-fg before:bg-inverse-fg active:before:opacity-[0.14]",
  secondary: "bg-surface text-fg shadow-button-secondary dark:bg-raised after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 before:bg-fg active:before:opacity-[0.08]",
  outline:
    "bg-surface text-fg shadow-[0_0_0_1px_var(--border-soft)] before:bg-fg active:before:opacity-[0.08] dark:bg-transparent dark:shadow-[0_0_0_1px_var(--border)]",
  ghost: "text-fg before:bg-fg active:before:opacity-[0.1]",
  destructive:
    "bg-[color-mix(in_srgb,var(--danger)_85%,black)] text-white shadow-[0_0_0_1px_rgb(0_0_0/0.08)] before:bg-black active:before:opacity-[0.16] dark:bg-[color-mix(in_srgb,var(--danger)_72%,black)]",
};

function Spinner({ reduce }: { reduce: boolean }) {
  return (
    <svg
      viewBox="0 0 20 20"
      fill="none"
      aria-hidden
      className="size-5"
      style={{ animation: reduce ? "none" : "ui-button-turn 0.75s linear infinite" }}
    >
      <circle cx="10" cy="10" r="7.25" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2" />
      <path d="M17.25 10A7.25 7.25 0 0 0 10 2.75" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}

export function Button({
  ref,
  variant = "primary",
  size = "md",
  shape = "rounded",
  loading = false,
  leadingIcon,
  trailingIcon,
  shortcut,
  type = "button",
  disabled,
  onClick,
  children,
  className = "",
  ...rest
}: ButtonProps) {
  const control = useRef<HTMLButtonElement>(null);
  useImperativeHandle(ref, () => control.current!, []);
  const reduce = useReduce();
  const s = SIZES[size];
  const hasLabel = children !== undefined && children !== null && children !== false && children !== "";
  const compact = variant === "link" || variant === "icon";
  const plain = compact && !loading && !leadingIcon && !trailingIcon && !shortcut?.length;
  const layout = compact ? "" : `isolate inline-flex shrink-0 select-none items-center justify-center whitespace-nowrap font-medium tracking-[-0.006em] outline-none transition-[box-shadow,color,opacity] before:pointer-events-none before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] before:opacity-0 before:transition-opacity before:duration-150 disabled:pointer-events-none disabled:opacity-[0.45] data-[loading]:pointer-events-none ${s.box} ${shape === "pill" ? "rounded-full" : s.round}`;
  const pop = { opacity: 0, scale: 0.5 };
  const shown = { opacity: 1, scale: 1 };
  const Content = reduce ? "span" : motion.span;
  const label = { opacity: loading && !leadingIcon ? 0 : 1 };
  const iconProps = reduce ? { style: { opacity: loading ? 0 : 1 } } : { initial: false, animate: loading ? pop : shown, transition: spring };
  const labelProps = reduce ? { style: label } : { initial: false, animate: label, transition: { duration: 0.15 } };
  const slot = leadingIcon ? "grid place-items-center" : `absolute inset-0 grid place-items-center ${s.icon}`;
  const spinner = reduce ? (
    loading && <span className={slot}><Spinner reduce /></span>
  ) : (
    <AnimatePresence initial={!leadingIcon}>
      {loading && (
        <motion.span key="spinner" className={slot} initial={pop} animate={shown} exit={pop} transition={spring}>
          <Spinner reduce={false} />
        </motion.span>
      )}
    </AnimatePresence>
  );

  return (
    <motion.button
      {...rest}
      ref={control}
      type={type}
      disabled={disabled}
      aria-busy={loading || rest["aria-busy"]}
      data-variant={variant}
      data-loading={loading || undefined}
      onClick={(e) => {
        if (loading) return e.preventDefault();
        onClick?.(e);
      }}
      whileTap={{ scale: reduce || disabled || loading ? 1 : 0.97 }}
      transition={reduce ? { duration: 0 } : spring}
      className={`ui-kit relative focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)] ${layout} ${VARIANTS[variant]} ${className}`}
    >
      {leadingIcon && (
        <span className={`grid shrink-0 place-items-center [&>*]:[grid-area:1/1] ${s.icon}`}>
          <Content className="grid place-items-center" {...iconProps}>{leadingIcon}</Content>
          {spinner}
        </span>
      )}
      {plain ? children : (hasLabel || trailingIcon || (shortcut && shortcut.length > 0)) && (
        <Content className="inline-flex items-center gap-[inherit]" {...labelProps}>
          {children}
          {trailingIcon && <span className={`grid shrink-0 place-items-center ${s.icon}`}>{trailingIcon}</span>}
          {shortcut && shortcut.length > 0 && (
            <kbd className={`inline-flex items-center gap-1 font-sans ${s.end}`}>
              {shortcut.map((k, i) => (
                <kbd
                  key={`${k}-${i}`}
                  className={`grid place-items-center bg-[color-mix(in_srgb,currentColor_18%,transparent)] px-1 font-sans text-[12px] font-medium leading-4 text-[color-mix(in_srgb,currentColor_75%,transparent)] ${s.key}`}
                >
                  {k}
                </kbd>
              ))}
            </kbd>
          )}
        </Content>
      )}
      {!leadingIcon && spinner}
    </motion.button>
  );
}
