import { Fragment, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { defaultSpringConfig, stepSpring, type SpringState } from "./composerTokens";
import "./composer-popover.css";

export interface ComposerPopoverItem {
  id: string;
  title: string;
  description?: string;
  ariaLabel?: string;
  icon: ReactNode;
  onSelect: () => void;
}

export interface ComposerPopoverGroup {
  id: string;
  label: string;
  items: readonly ComposerPopoverItem[];
}

export interface ComposerPopoverProps {
  open: boolean;
  id: string;
  ariaLabel: string;
  groups: readonly ComposerPopoverGroup[];
  selectedId?: string;
  anchorLeft?: number;
  placement?: "above" | "below";
  emptyText?: string;
  statusText?: string;
  errorText?: string;
  footerHint?: string;
  onHighlight?: (id: string) => void;
  onClose?: () => void;
  closeLabel?: string;
  closeDescription?: string;
}

interface PopoverSnapshot {
  ariaLabel: string;
  groups: readonly ComposerPopoverGroup[];
  selectedId?: string;
  anchorLeft: number;
  placement: "above" | "below";
  emptyText?: string;
  statusText?: string;
  errorText?: string;
  footerHint: string;
}

const exitDurationMs = 135;
const maxScrollHeightPx = 264;
const popoverWidthPx = 312;

function prefersReducedMotion(): boolean {
  return typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function ReturnKeyGlyph() {
  return (
    <svg className="composer-popover-return" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M13 3.5V8a2 2 0 0 1-2 2H4.25" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
      <path d="M6.75 7.5 4.25 10l2.5 2.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function ComposerPopover({
  open,
  id,
  ariaLabel,
  groups,
  selectedId,
  anchorLeft = 0,
  placement = "above",
  emptyText,
  statusText,
  errorText,
  footerHint = "↑↓ 移动 · ↵ 选择 · esc 关闭",
  onHighlight,
  onClose,
  closeLabel,
  closeDescription,
}: ComposerPopoverProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const itemsRef = useRef<HTMLDivElement>(null);
  const highlightRef = useRef<HTMLDivElement>(null);
  const itemRefs = useRef(new Map<string, HTMLButtonElement>());
  const springYRef = useRef<SpringState>({ value: 0, velocity: 0 });
  const springHRef = useRef<SpringState>({ value: 48, velocity: 0 });
  const hasHighlightRef = useRef(false);
  const [closing, setClosing] = useState<PopoverSnapshot | null>(null);
  const [scrollHeightPx, setScrollHeightPx] = useState<number | undefined>(undefined);
  const [clampedLeft, setClampedLeft] = useState(anchorLeft);
  const [highlightVisible, setHighlightVisible] = useState(false);

  const lastSnapshotRef = useRef<PopoverSnapshot | null>(null);
  const reduced = prefersReducedMotion();

  const nonEmptyGroups = groups.filter(group => group.items.length > 0);
  const totalItems = nonEmptyGroups.reduce((sum, group) => sum + group.items.length, 0);

  useEffect(() => {
    if (open) {
      setClosing(null);
      lastSnapshotRef.current = {
        ariaLabel,
        groups: nonEmptyGroups,
        selectedId,
        anchorLeft: clampedLeft,
        placement,
        emptyText,
        statusText,
        errorText,
        footerHint,
      };
      return;
    }
    hasHighlightRef.current = false;
    setHighlightVisible(false);
    if (!lastSnapshotRef.current || reduced) {
      setClosing(null);
      return;
    }
    setClosing(lastSnapshotRef.current);
    const timer = window.setTimeout(() => {
      setClosing(null);
      lastSnapshotRef.current = null;
    }, exitDurationMs);
    return () => window.clearTimeout(timer);
  }, [open, reduced]);

  useEffect(() => {
    if (!open) return;
    lastSnapshotRef.current = {
      ariaLabel,
      groups: nonEmptyGroups,
      selectedId,
      anchorLeft: clampedLeft,
      placement,
      emptyText,
      statusText,
      errorText,
      footerHint,
    };
  }, [open, ariaLabel, nonEmptyGroups, selectedId, clampedLeft, placement, emptyText, statusText, errorText, footerHint]);

  useLayoutEffect(() => {
    if (!open) return;
    const hostWidth = containerRef.current?.parentElement?.clientWidth ?? 0;
    const width = containerRef.current?.offsetWidth || popoverWidthPx;
    if (hostWidth > width) {
      setClampedLeft(Math.max(0, Math.min(anchorLeft, hostWidth - width)));
    } else {
      setClampedLeft(0);
    }
  }, [open, anchorLeft, totalItems]);

  useLayoutEffect(() => {
    if (!open || !scrollRef.current || !itemsRef.current) return;
    const natural = itemsRef.current.scrollHeight;
    if (natural > 0) {
      setScrollHeightPx(Math.min(natural, maxScrollHeightPx));
    }
  }, [open, nonEmptyGroups, statusText, errorText, emptyText]);

  useLayoutEffect(() => {
    if (!open || !selectedId) {
      setHighlightVisible(false);
      return;
    }
    const row = itemRefs.current.get(selectedId);
    const highlight = highlightRef.current;
    if (!row || !highlight) {
      setHighlightVisible(false);
      return;
    }
    row.scrollIntoView?.({ block: "nearest" });
    const targetY = row.offsetTop;
    const targetH = row.offsetHeight || 48;
    setHighlightVisible(true);

    if (!hasHighlightRef.current || reduced) {
      hasHighlightRef.current = true;
      springYRef.current = { value: targetY, velocity: 0 };
      springHRef.current = { value: targetH, velocity: 0 };
      highlight.style.setProperty("--highlight-y", `${targetY}px`);
      highlight.style.setProperty("--highlight-h", `${targetH}px`);
      return;
    }

    let rafId = 0;
    let lastTime = performance.now();
    const tick = (now: number) => {
      const dt = Math.max(0.001, (now - lastTime) / 1000);
      lastTime = now;
      const nextY = stepSpring(springYRef.current, targetY, dt, defaultSpringConfig);
      const nextH = stepSpring(springHRef.current, targetH, dt, defaultSpringConfig);
      springYRef.current = { value: nextY.value, velocity: nextY.velocity };
      springHRef.current = { value: nextH.value, velocity: nextH.velocity };
      highlight.style.setProperty("--highlight-y", `${nextY.value}px`);
      highlight.style.setProperty("--highlight-h", `${nextH.value}px`);
      if (!nextY.settled || !nextH.settled) {
        rafId = window.requestAnimationFrame(tick);
      }
    };
    rafId = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(rafId);
  }, [open, selectedId, totalItems, reduced]);

  if (!open) {
    if (!closing) return null;
    return (
      <div
        className="composer-popover"
        data-state="closing"
        data-placement={closing.placement}
        aria-hidden="true"
        style={{ "--popover-x": `${closing.anchorLeft}px` } as React.CSSProperties}
      >
        <div className="composer-popover-scroll" style={scrollHeightPx ? { height: `${scrollHeightPx}px` } : undefined}>
          <div className="composer-popover-items">
            {closing.groups.map(group => (
              <div key={group.id} className="composer-popover-group">
                <div className="composer-popover-group-label">{group.label}</div>
                {group.items.map(item => (
                  <div
                    key={item.id}
                    className="composer-popover-item"
                    data-ghost-selected={item.id === closing.selectedId || undefined}
                  >
                    <span className="composer-popover-item-icon">{item.icon}</span>
                    <span className="composer-popover-item-text">
                      <span className="composer-popover-item-title">{item.title}</span>
                      {item.description && <span className="composer-popover-item-desc">{item.description}</span>}
                    </span>
                    {item.id === closing.selectedId && <ReturnKeyGlyph />}
                  </div>
                ))}
              </div>
            ))}
          </div>
        </div>
        <div className="composer-popover-footer">{closing.footerHint}</div>
      </div>
    );
  }

  let flatIndex = 0;

  return (
    <div
      ref={containerRef}
      className="composer-popover"
      role="group"
      aria-label={ariaLabel}
      data-state="open"
      data-placement={placement}
      style={{ "--popover-x": `${clampedLeft}px` } as React.CSSProperties}
    >
      <div
        ref={scrollRef}
        id={id}
        className="composer-popover-scroll"
        style={scrollHeightPx ? { height: `${scrollHeightPx}px` } : undefined}
      >
        <div ref={itemsRef} className="composer-popover-items">
          <div
            ref={highlightRef}
            className="composer-popover-highlight"
            data-visible={highlightVisible || undefined}
            aria-hidden="true"
          />
          {nonEmptyGroups.length > 0 ? (
            nonEmptyGroups.map(group => (
              <div key={group.id} className="composer-popover-group">
                <div className="composer-popover-group-label">{group.label}</div>
                {group.items.map(item => {
                  const index = flatIndex++;
                  const selected = item.id === selectedId;
                  return (
                    <button
                      key={item.id}
                      ref={node => {
                        if (node) itemRefs.current.set(item.id, node);
                        else itemRefs.current.delete(item.id);
                      }}
                      id={`${id}-${index}`}
                      type="button"
                      className="composer-popover-item"
                      aria-label={item.ariaLabel}
                      data-selected={selected}
                      onMouseEnter={() => onHighlight?.(item.id)}
                      onMouseDown={event => event.preventDefault()}
                      onClick={item.onSelect}
                    >
                      <span className="composer-popover-item-icon">{item.icon}</span>
                      <span className="composer-popover-item-text">
                        <span className="composer-popover-item-title">{item.title}</span>
                        {item.description && <span className="composer-popover-item-desc">{item.description}</span>}
                      </span>
                      <ReturnKeyGlyph />
                    </button>
                  );
                })}
              </div>
            ))
          ) : (
            <div className="composer-popover-state">
              {errorText ? (
                <span className="composer-popover-error" role="alert">{errorText}</span>
              ) : statusText ? (
                <span className="composer-popover-status" role="status">{statusText}</span>
              ) : emptyText ? (
                <Fragment>
                  <span className="composer-popover-status" role="status">{emptyText}</span>
                  {onClose && closeLabel && (
                    <button
                      type="button"
                      className="button-link composer-popover-close"
                      aria-description={closeDescription}
                      onClick={onClose}
                    >
                      {closeLabel}
                    </button>
                  )}
                </Fragment>
              ) : null}
            </div>
          )}
        </div>
      </div>
      <div className="composer-popover-footer">
        <span>{footerHint}</span>
        {errorText && onClose && closeLabel && (
          <button
            type="button"
            className="button-link composer-popover-close"
            aria-label={closeDescription || closeLabel}
            onClick={onClose}
          >
            {closeLabel}
          </button>
        )}
      </div>
    </div>
  );
}
