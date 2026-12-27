import {
  useCallback, useId, useImperativeHandle, useLayoutEffect, useRef,
  type ComponentProps, type MouseEvent, type ReactNode, type RefObject,
} from "react";
import { Info, Trash2, X } from "lucide-react";
import { openDialogStep } from "./dialogStep";
import { useReduce } from "./useReduce";
import "./dialog.css";

type Control = {
  open: boolean;
  onDismiss: () => void;
  trigger?: HTMLElement | null;
  initialFocus?: RefObject<HTMLElement | null>;
} | {
  open?: undefined;
  onDismiss?: never;
  trigger?: never;
  initialFocus?: never;
};

export type DialogProps = Omit<ComponentProps<"dialog">, "title" | "open"> & Control & {
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  tone?: "default" | "danger";
  closeLabel?: string | false;
  busy?: boolean;
  bodyClassName?: string;
  footer?: ReactNode;
  onExitComplete?: () => void;
};

function outside({ currentTarget, target, clientX, clientY }: MouseEvent<HTMLDialogElement>) {
  if (target !== currentTarget) return false;
  const { left, right, top, bottom } = currentTarget.getBoundingClientRect();
  return clientX < left || clientX >= right || clientY < top || clientY >= bottom;
}

export function Dialog({
  ref, open, onDismiss, trigger, initialFocus, title, description, icon, tone = "default", closeLabel = "关闭",
  busy, className = "", bodyClassName = "", children, footer, onCancel, onClose, onExitComplete, onKeyDown,
  onPointerDown, onClick, ...props
}: DialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const restore = useRef<(() => void) | null>(null);
  const backdrop = useRef(false);
  const headingId = useId();
  const descriptionId = useId();
  const reduce = useReduce();
  useImperativeHandle(ref, () => dialog.current!, []);

  const closeStep = useCallback(() => {
    restore.current?.();
    restore.current = null;
  }, []);

  useLayoutEffect(() => closeStep, [closeStep]);
  useLayoutEffect(() => {
    if (!open) return closeStep();
    if (restore.current) return;
    restore.current = openDialogStep(dialog.current!, trigger);
    initialFocus?.current?.focus({ preventScroll: true });
  }, [open, trigger, initialFocus, closeStep]);

  function dismiss() {
    if (busy) return;
    if (onDismiss) onDismiss();
    else dialog.current?.close();
  }

  const DefaultIcon = tone === "danger" ? Trash2 : Info;
  return <dialog ref={dialog} className={`ui-kit ui-dialog ui-layer ${className}`} data-tone={tone}
    data-reduce={reduce || undefined} aria-busy={busy || undefined}
    aria-labelledby={props["aria-label"] ? undefined : headingId}
    aria-describedby={description ? descriptionId : undefined} {...props}
    onKeyDown={event => {
      onKeyDown?.(event);
      if (event.key !== "Escape") return;
      event.stopPropagation();
      if (busy || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) event.preventDefault();
    }}
    onCancel={event => {
      event.stopPropagation();
      if (event.target !== event.currentTarget) return;
      if (busy) return event.preventDefault();
      onCancel?.(event);
      if (onDismiss && !event.defaultPrevented) {
        event.preventDefault();
        dismiss();
      }
    }}
    onClose={event => {
      event.stopPropagation();
      const node = event.currentTarget;
      if (event.target !== node || node.open || node.dataset.suspended) return;
      onClose?.(event);
      if (!onExitComplete) return;
      const transitions = node.getAnimations?.() ?? [];
      void Promise.allSettled(transitions.map(item => item.finished)).then(() => {
        if (node.isConnected && !node.open && !node.dataset.suspended) onExitComplete();
      });
    }}
    onPointerDown={event => {
      backdrop.current = outside(event);
      onPointerDown?.(event);
    }}
    onClick={event => {
      onClick?.(event);
      if (event.defaultPrevented || event.target !== event.currentTarget) return;
      event.stopPropagation();
      if (outside(event) && (backdrop.current || !event.detail)) dismiss();
    }}>
    <header className="ui-layer-header">
      {icon !== false && <span className="ui-layer-icon" aria-hidden>{icon ?? <DefaultIcon size={20} strokeWidth={1.5} />}</span>}
      <div>
        <h2 id={headingId} tabIndex={-1}>{title}</h2>
        {description && <div className="ui-layer-description" id={descriptionId}>{description}</div>}
      </div>
      {closeLabel && <button type="button" className="ui-layer-close" aria-label={closeLabel} disabled={busy} onClick={dismiss}>
        <X size={20} strokeWidth={1.5} aria-hidden />
      </button>}
    </header>
    {children != null && <div className={`ui-dialog-body ${bodyClassName}`}>{children}</div>}
    {footer && <footer className="ui-layer-footer">{footer}</footer>}
  </dialog>;
}
