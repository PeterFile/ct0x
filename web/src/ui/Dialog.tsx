import { t } from "../i18n/ui";
import {
  useCallback, useId, useImperativeHandle, useLayoutEffect, useRef, useState,
  type ComponentProps, type MouseEvent, type ReactNode, type Ref, type RefObject,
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

export type DialogSurfaceProps = Omit<ComponentProps<"dialog">, "title" | "open"> & Control & {
  busy?: boolean;
  dismissOnBackdrop?: boolean;
  onExitComplete?: () => void;
};

export type DialogProps = DialogSurfaceProps & {
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  tone?: "default" | "danger";
  closeLabel?: string | false;
  headingRef?: Ref<HTMLHeadingElement>;
  bodyRef?: Ref<HTMLDivElement>;
  bodyClassName?: string;
  footer?: ReactNode;
};

export function useDialogEntry<T>() {
  const [entry, setEntry] = useState<{ key: number; value: T }>();
  const show = useCallback((value: T | undefined) => {
    setEntry(previous => value === undefined ? undefined : { key: (previous?.key ?? 0) + 1, value });
  }, []);
  return [entry?.value, show, entry?.key] as const;
}

export function useDialogExit(onExitComplete: () => void) {
  const [open, setOpen] = useState(true);
  return { open, onDismiss: () => setOpen(false), onExitComplete };
}

function outside({ currentTarget, target, clientX, clientY }: MouseEvent<HTMLDialogElement>) {
  if (target !== currentTarget) return false;
  const { left, right, top, bottom } = currentTarget.getBoundingClientRect();
  return clientX < left || clientX >= right || clientY < top || clientY >= bottom;
}

function dismiss(node: HTMLDialogElement, onDismiss?: () => void) {
  if (!node.open || node.dataset.suspended) return;
  if (onDismiss) onDismiss();
  else node.close();
}

export function DialogSurface({
  ref, open, onDismiss, trigger, initialFocus, busy, dismissOnBackdrop = true, className = "",
  onCancel, onClose, onExitComplete, onKeyDown, onBeforeToggle, onCompositionStart, onCompositionEnd,
  onPointerDown, onClick, ...props
}: DialogSurfaceProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const restore = useRef<(() => void) | null>(null);
  const backdrop = useRef(false);
  const composing = useRef(false);
  const cycle = useRef(0);
  const reduce = useReduce();
  useImperativeHandle(ref, () => dialog.current!, []);

  const closeStep = useCallback(() => {
    const finish = restore.current;
    restore.current = null;
    finish?.();
  }, []);

  useLayoutEffect(() => closeStep, [closeStep]);
  useLayoutEffect(() => {
    if (!open) {
      const node = dialog.current!;
      if (!restore.current || !node.open || reduce || !node.getAnimations || !("inert" in node) || !globalThis.CSS?.supports ||
          CSS.supports("overlay", "auto")) return closeStep();
      node.dataset.exiting = "true";
      const pending = node.getAnimations().filter(item =>
        "transitionProperty" in item && (item.transitionProperty === "transform" || item.transitionProperty === "opacity"));
      const inert = node.inert;
      node.inert = true;
      let active = true;
      const reset = () => {
        if (!active) return;
        active = false;
        delete node.dataset.exiting;
        node.inert = inert;
      };
      void Promise.allSettled(pending.map(item => item.finished)).then(() => {
        if (active) closeStep();
        reset();
      });
      return reset;
    }
    if (restore.current) {
      if (dialog.current === document.activeElement || !dialog.current?.contains(document.activeElement)) {
        initialFocus?.current?.focus({ preventScroll: true });
      }
      return;
    }
    cycle.current++;
    restore.current = openDialogStep(dialog.current!, trigger);
    initialFocus?.current?.focus({ preventScroll: true });
  }, [open, trigger, initialFocus, closeStep, reduce]);

  return <dialog ref={dialog} className={`ui-layer ${className}`}
    data-reduce={reduce || undefined} aria-busy={busy || undefined} {...props}
    onBeforeToggle={event => {
      if (event.target === event.currentTarget && event.newState === "open") cycle.current++;
      onBeforeToggle?.(event);
    }}
    onCompositionStart={event => {
      if ((event.target as Element).closest("dialog") === event.currentTarget) composing.current = true;
      onCompositionStart?.(event);
    }}
    onCompositionEnd={event => {
      if ((event.target as Element).closest("dialog") === event.currentTarget) composing.current = false;
      onCompositionEnd?.(event);
    }}
    onKeyDown={event => {
      if (event.currentTarget.dataset.exiting) {
        event.stopPropagation();
        return event.preventDefault();
      }
      if (event.key === "Escape") {
        event.stopPropagation();
        if (event.defaultPrevented || (event.target as Element).closest("dialog") !== event.currentTarget) return;
        if (busy || composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return event.preventDefault();
      }
      onKeyDown?.(event);
    }}
    onCancel={event => {
      event.stopPropagation();
      const node = event.currentTarget;
      if (event.target !== node || !node.open || node.dataset.suspended) return;
      if (node.dataset.exiting || busy || composing.current) return event.preventDefault();
      onCancel?.(event);
      if (onDismiss && !event.defaultPrevented) {
        event.preventDefault();
        dismiss(node, onDismiss);
      }
    }}
    onClose={event => {
      event.stopPropagation();
      const node = event.currentTarget;
      if (event.target !== node || node.open || node.dataset.suspended || (open && !restore.current)) return;
      composing.current = false;
      const exit = ++cycle.current;
      closeStep();
      onClose?.(event);
      if (!onExitComplete || !node.isConnected || node.open || node.dataset.suspended) return;
      const transitions = node.getAnimations?.() ?? [];
      if (!transitions.length) return onExitComplete();
      void Promise.allSettled(transitions.map(item => item.finished)).then(() => {
        if (cycle.current === exit && node.isConnected && !node.open && !node.dataset.suspended) onExitComplete();
      });
    }}
    onPointerDown={event => {
      onPointerDown?.(event);
      backdrop.current = !event.defaultPrevented && outside(event);
    }}
    onClick={event => {
      const pressedOutside = backdrop.current;
      backdrop.current = false;
      onClick?.(event);
      if (event.defaultPrevented || event.target !== event.currentTarget) return;
      event.stopPropagation();
      if (!busy && dismissOnBackdrop && (pressedOutside || !event.detail) && outside(event)) dismiss(event.currentTarget, onDismiss);
    }} />;
}

export function Dialog({
  title, description, icon, tone = "default", closeLabel = t("关闭"), className = "", headingRef,
  bodyRef, bodyClassName = "", children, footer, ...props
}: DialogProps) {
  const headingId = useId();
  const descriptionId = useId();
  const DefaultIcon = tone === "danger" ? Trash2 : Info;
  return <DialogSurface className={`ui-kit ui-dialog ui-layer-panel ${className}`} data-tone={tone}
    aria-labelledby={props["aria-label"] ? undefined : headingId}
    aria-describedby={description ? descriptionId : undefined} {...props}>
    <header className="ui-layer-header">
      {icon !== false && <span className="ui-layer-icon" aria-hidden>{icon ?? <DefaultIcon size={20} strokeWidth={1.5} />}</span>}
      <div>
        <h2 ref={headingRef} id={headingId} tabIndex={-1}>{title}</h2>
        {description && <div className="ui-layer-description" id={descriptionId}>{description}</div>}
      </div>
      {closeLabel && <button type="button" className="ui-layer-close" aria-label={closeLabel} disabled={props.busy}
        onClick={event => dismiss(event.currentTarget.closest("dialog")!, props.onDismiss)}>
        <X size={20} strokeWidth={1.5} aria-hidden />
      </button>}
    </header>
    {children != null && <div ref={bodyRef} className={`ui-dialog-body ${bodyClassName}`}>{children}</div>}
    {footer && <footer className="ui-layer-footer">{footer}</footer>}
  </DialogSurface>;
}
