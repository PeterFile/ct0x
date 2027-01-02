import { t } from "../i18n/ui";
import { useEffect, useEffectEvent, useId, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { AnimatePresence, motion, MotionConfig, useIsPresent } from "motion/react";
import { CircleCheck, CircleX, Info, TriangleAlert, X } from "lucide-react";
import { useReduce } from "./useReduce";
import "./toast.css";

export type ToastVariant = "default" | "info" | "success" | "warning" | "error" | "loading";

export interface ToastItem {
  id: string;
  title: ReactNode;
  description?: ReactNode;
  variant?: ToastVariant;
  duration?: number;
  action?: { label: string; onClick: () => void };
  dismissible?: boolean;
  dismissLabel?: string;
}

export interface ToastProps {
  items: readonly ToastItem[];
  onDismiss: (id: string) => void;
  compact?: boolean;
  className?: string;
}

const icons = {
  info: Info,
  success: CircleCheck,
  warning: TriangleAlert,
  error: CircleX,
};

function ToastIcon({ variant }: { variant: ToastVariant }) {
  if (variant === "default") return null;
  if (variant === "loading") return <svg aria-hidden="true" width="20" height="20" viewBox="0 0 20 20" className="toast-spinner">
    <circle cx="10" cy="10" r="7.25" fill="none" stroke="currentColor" strokeOpacity="0.25" strokeWidth="1.5" />
    <path d="M17.25 10A7.25 7.25 0 0 0 10 2.75" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
  </svg>;
  const Icon = icons[variant];
  return <Icon aria-hidden="true" size={20} strokeWidth={1.5} className="toast-icon" />;
}

function ToastCard({ item, compact, paused, depth, layer, onDismiss, ref }: {
  item: ToastItem;
  compact: boolean;
  paused: boolean;
  depth: number;
  layer: number;
  onDismiss: ToastProps["onDismiss"];
  ref?: Ref<HTMLDivElement>;
}) {
  const { id, variant = "default", title, description, action, dismissible = true, dismissLabel = t("关闭通知") } = item;
  const heading = useId();
  const reduce = useReduce();
  const present = useIsPresent();
  const duration = variant === "loading" ? 0 : item.duration ?? 0;
  const elapsed = useRef(0);
  const expire = useEffectEvent(() => onDismiss(id));
  useEffect(() => {
    elapsed.current = 0;
  }, [duration, variant]);
  useEffect(() => {
    if (!present || paused || duration <= 0) return;
    const start = performance.now();
    const timer = window.setTimeout(expire, duration - elapsed.current);
    return () => {
      window.clearTimeout(timer);
      elapsed.current += performance.now() - start;
    };
  }, [present, paused, duration, variant]);

  const behind = depth > 0;
  const hidden = behind || !present;
  return <motion.div
    ref={ref}
    className="toast-card"
    data-id={id}
    data-variant={variant}
    data-behind={behind || undefined}
    data-reduced={reduce || undefined}
    aria-hidden={hidden || undefined}
    inert={hidden}
    role={variant === "warning" || variant === "error" ? "alert" : "status"}
    layout={!reduce}
    initial={reduce ? false : { opacity: 0, y: -12, scale: 0.96 }}
    animate={{ opacity: depth < 3 ? 1 : 0, y: Math.min(depth, 2) * 12, scale: 1, scaleX: 1 - Math.min(depth, 2) * 0.05 }}
    exit={{ opacity: 0, scale: reduce ? 1 : 0.96, transition: { duration: reduce ? 0 : 0.15 } }}
    transition={{ duration: reduce ? 0 : 0.24, ease: [0.22, 1, 0.36, 1] }}
    style={{ zIndex: present ? layer : 0 }}
    onKeyDown={event => {
      if (!dismissible || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      event.stopPropagation();
      event.preventDefault();
      onDismiss(id);
    }}
  >
    <div className="toast-row">
      {reduce ? <ToastIcon variant={variant} /> : <AnimatePresence initial={false} mode="wait">
        {variant !== "default" && <motion.span key={variant} className="toast-symbol"
          initial={{ opacity: 0.4, scale: 0.62 }}
          animate={{ opacity: 1, scale: 1 }}
          exit={{ opacity: 0.5, scale: 0.75, transition: { duration: 0.02 } }}
          transition={{ duration: 0.2, ease: "easeOut" }}>
          <ToastIcon variant={variant} />
        </motion.span>}
      </AnimatePresence>}
      <div className="toast-copy">
        <div id={heading} className="toast-title">{title}</div>
        {!compact && description && <div className="toast-description">{description}</div>}
        {action && <button type="button" className="toast-action" onClick={action.onClick}>{action.label}</button>}
      </div>
      {dismissible && <button type="button" className="toast-close" aria-label={dismissLabel} aria-describedby={heading} onClick={() => onDismiss(id)}>
        <X aria-hidden="true" size={16} strokeWidth={1.5} />
      </button>}
    </div>
  </motion.div>;
}

const stacks = new Set<HTMLDivElement>();

function placeNotifications() {
  let offset = 0;
  for (const stack of stacks) {
    const height = stack.offsetHeight;
    if (!height) continue;
    stack.style.setProperty("--toast-offset", offset + "px");
    offset += height + parseFloat(getComputedStyle(stack).marginBottom) + 8;
  }
}

export function Toast({ items, onDismiss, compact = false, className = "" }: ToastProps) {
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const stack = useRef<HTMLDivElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const expanded = hovered || focused;

  useLayoutEffect(() => {
    const node = stack.current!;
    if (typeof node.showPopover === "function") {
      node.setAttribute("popover", "manual");
      node.showPopover();
    }
    stacks.add(node);
    placeNotifications();
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(placeNotifications) : undefined;
    observer?.observe(node);
    return () => {
      observer?.disconnect();
      stacks.delete(node);
      placeNotifications();
    };
  }, []);

  function dismiss(id: string) {
    const box = stack.current;
    if (box?.contains(document.activeElement)) {
      const buttons = Array.from(box.querySelectorAll<HTMLElement>(".toast-card:not([inert]) .toast-close"));
      const index = buttons.findIndex(button => button.closest<HTMLElement>(".toast-card")?.dataset.id === id);
      if (index !== -1 && buttons[index].closest(".toast-card")?.contains(document.activeElement)) {
        (buttons[index + 1] ?? buttons[index - 1] ?? previous.current)?.focus({ preventScroll: true });
      }
    }
    onDismiss(id);
  }

  return <div ref={stack} className={`ui-kit toast-stack ${className}`}
    role={items.length > 1 ? "group" : undefined}
    aria-label={items.length > 1 ? t("通知列表") : undefined}
    tabIndex={items.length > 1 && items[0].dismissible === false && !items[0].action ? 0 : undefined}
    data-compact={compact || undefined}
    data-expanded={expanded || undefined}
    onMouseEnter={() => setHovered(true)}
    onMouseLeave={() => setHovered(false)}
    onFocus={event => {
      if (!event.currentTarget.contains(event.relatedTarget)) {
        previous.current = event.relatedTarget instanceof HTMLElement ? event.relatedTarget : null;
      }
      setFocused(true);
    }}
    onBlur={event => {
      if (!event.currentTarget.contains(event.relatedTarget)) setFocused(false);
    }}>
    <MotionConfig transformPagePoint={point => {
      const box = stack.current;
      if (!box) return point;
      const { width, height } = box.getBoundingClientRect();
      if (!width || !height) return point;
      const style = getComputedStyle(box);
      return { x: point.x * parseFloat(style.width) / width, y: point.y * parseFloat(style.height) / height };
    }}>
      <AnimatePresence mode={items.length ? "popLayout" : "sync"} onExitComplete={() => {
        if (!items.length) {
          setFocused(false);
          setHovered(false);
        }
      }}>
        {items.map((item, index) => <ToastCard key={item.id} item={item} compact={compact}
          paused={expanded} depth={expanded ? 0 : index} layer={items.length - index} onDismiss={dismiss} />)}
      </AnimatePresence>
    </MotionConfig>
  </div>;
}
