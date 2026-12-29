import { t } from "../i18n/ui";
import { useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { CircleCheck, Info, OctagonAlert, TriangleAlert, X } from "lucide-react";
import { useReduce } from "./useReduce";
import "./notices.css";

export type AlertBannerVariant = "info" | "success" | "warning" | "danger";

export interface AlertBannerAction {
  label: string;
  onClick?: () => void;
  href?: string;
  disabled?: boolean;
  describedBy?: string;
}

export interface AlertBannerProps {
  id?: string;
  announce?: boolean;
  size?: "sm" | "md";
  variant?: AlertBannerVariant;
  title: ReactNode;
  children?: ReactNode;
  icon?: ReactNode | false;
  action?: AlertBannerAction;
  dismissible?: boolean;
  dismissLabel?: string;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  className?: string;
}

const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";
const ease = [0.22, 1, 0.36, 1] as const;
const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function focusAround(box: HTMLElement) {
  const all = Array.from((box.closest("dialog[open]") ?? document).querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => !box.contains(el) && el.getClientRects().length > 0);
  const next =
    all.find((el) => box.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING) ??
    all.reverse().find((el) => box.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_PRECEDING);
  next?.focus();
}

const VARIANTS: Record<AlertBannerVariant, { fill: string; ink: string; icon: ReactNode }> = {
  info: { fill: "bg-select-soft dark:bg-[color-mix(in_srgb,var(--select)_18%,transparent)]", ink: "text-select-text", icon: <Info size={20} strokeWidth={1.5} /> },
  success: { fill: "alert-success", ink: "text-success-text", icon: <CircleCheck size={20} strokeWidth={1.5} /> },
  warning: { fill: "alert-warning", ink: "text-warning-text", icon: <TriangleAlert size={20} strokeWidth={1.5} /> },
  danger: { fill: "alert-danger", ink: "text-danger-text", icon: <OctagonAlert size={20} strokeWidth={1.5} /> },
};

export function AlertBanner({
  id,
  announce = true,
  size = "md",
  variant = "info",
  title,
  children,
  icon,
  action,
  dismissible = false,
  dismissLabel = t("关闭提示"),
  open: openProp,
  defaultOpen = true,
  onOpenChange,
  className = "",
}: AlertBannerProps) {
  const [inner, setInner] = useState(defaultOpen);
  const open = openProp ?? inner;
  const reduce = useReduce();
  const small = size === "sm";
  const v = VARIANTS[variant];
  const urgent = variant === "warning" || variant === "danger";
  const box = useRef<HTMLDivElement>(null);

  const close = () => {
    if (box.current?.contains(document.activeElement)) focusAround(box.current);
    if (openProp === undefined) setInner(false);
    onOpenChange?.(false);
  };

  const pill = `alert-action relative inline-flex min-h-8 max-w-full shrink-0 items-center justify-center whitespace-normal wrap-anywhere text-center rounded-ui-control bg-surface px-3 py-1.5 @md:max-w-[50%] text-[13px] font-medium leading-[18px] text-fg shadow-[var(--shadow-btn-secondary)] dark:bg-raised after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 transition-[scale] active:scale-[0.97] ${focusRing}`;

  return (
    <AnimatePresence initial={false}>
      {open && (
        <motion.div
          key="banner"
          ref={box}
          id={id}
          role={announce ? (urgent ? "alert" : "status") : undefined}
          data-tone={variant}
          initial={reduce ? false : { height: 0, opacity: 0, overflow: "hidden" }}
          animate={{ height: "auto", opacity: 1, transitionEnd: { overflow: "visible" } }}
          exit={reduce ? { opacity: 0 } : { height: 0, marginTop: 0, marginBottom: 0, opacity: 0, overflow: "hidden" }}
          transition={reduce ? { duration: 0 } : { duration: 0.3, ease, opacity: { duration: 0.2 } }}
          className={`ui-kit min-w-0 wrap-anywhere ${className}`}
        >
          <div className={`@container flex items-start transition-colors duration-200 ${v.fill} ${small ? "gap-2 rounded-ui-card py-2 pl-2.5" : "gap-3 rounded-ui-overlay py-3 pl-3.5"} ${dismissible ? "pr-2" : small ? "pr-2.5" : "pr-3.5"}`}>
            {icon !== false && (
              <span className="relative mt-px size-5 shrink-0">
                <AnimatePresence initial={false}>
                  <motion.span
                    key={variant}
                    initial={reduce ? false : { opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0, transition: { duration: reduce ? 0 : 0.1 } }}
                    transition={{ duration: reduce ? 0 : 0.2 }}
                    className={`absolute inset-0 flex items-center justify-center [&_svg]:size-5 ${v.ink}`}
                  >
                    {icon ?? v.icon}
                  </motion.span>
                </AnimatePresence>
              </span>
            )}
            <div className="flex min-w-0 flex-1 flex-col gap-2.5 @md:flex-row @md:items-center @md:gap-4">
              <AnimatePresence mode="popLayout" initial={false}>
              <motion.div
                key={variant}
                initial={reduce ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0, transition: { duration: reduce ? 0 : 0.1 } }}
                transition={{ duration: reduce ? 0 : 0.2 }}
                className="min-w-0 flex-1"
              >
                <p className={`font-medium leading-5 text-fg ${small ? "text-[13px]" : "text-[14px]"}`}>
                  {title}
                </p>
                {children && <div className="mt-0.5 text-[13px] leading-5 text-fg-muted">{children}</div>}
              </motion.div>
              </AnimatePresence>
              {action &&
                (action.href ? (
                  <a href={action.disabled ? undefined : action.href} aria-disabled={action.disabled} aria-describedby={action.describedBy} onClick={action.disabled ? undefined : action.onClick} className={`${pill} self-start @md:self-center`}>
                    {action.label}
                  </a>
                ) : (
                  <button type="button" disabled={action.disabled} aria-describedby={action.describedBy} onClick={action.onClick} className={`${pill} self-start @md:self-center`}>
                    {action.label}
                  </button>
                ))}
            </div>
            {dismissible && (
              <motion.button
                type="button"
                aria-label={dismissLabel}
                onClick={close}
                whileTap={{ scale: reduce ? 1 : 0.92 }}
                transition={reduce ? { duration: 0 } : undefined}
                className={`${small ? "-my-0.5 size-6" : "-my-1 size-8"} flex shrink-0 items-center justify-center rounded-full text-fg-muted transition-colors hover:bg-fg/[0.06] hover:text-fg ${focusRing}`}
              >
                <X size={16} strokeWidth={1.5} />
              </motion.button>
            )}
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
