import { t } from "../../i18n/chat";
import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { defaultSpringConfig, stepSpring, type SpringState } from "./composerTokens";
import { usePanelEntrance } from "../../ui/usePanelEntrance";
import { Button } from "../../ui/Button";
import { ScrollRail } from "../../ui/ScrollRail";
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
const maxScrollHeightPx = 254;
const popoverWidthPx = 312;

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
  footerHint = t("↑↓ 移动 · ↵ 选择 · esc 关闭"),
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
  const lastSnapshotRef = useRef<PopoverSnapshot | null>(null);
  const [prevOpen, setPrevOpen] = useState(open);
  const [exiting, setExiting] = useState(false);
  const [scrollHeightPx, setScrollHeightPx] = useState<number | undefined>(undefined);
  const [clampedLeft, setClampedLeft] = useState(anchorLeft);
  const [highlightVisible, setHighlightVisible] = useState(false);

  const reduced = usePanelEntrance(containerRef, open, placement === "above" ? "top" : "bottom");

  const nonEmptyGroups = useMemo(
    () => groups.filter(group => group.items.length > 0),
    [groups],
  );
  const totalItems = useMemo(
    () => nonEmptyGroups.reduce((sum, group) => sum + group.items.length, 0),
    [nonEmptyGroups],
  );
  const layoutKey = useMemo(
    () => nonEmptyGroups.map(group => `${group.id}:${group.items.map(item => item.id).join(",")}`).join("|"),
    [nonEmptyGroups],
  );

  if (open) {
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
  }

  if (exiting && reduced) setExiting(false);
  if (open !== prevOpen) {
    setPrevOpen(open);
    if (!open && !reduced && lastSnapshotRef.current && lastSnapshotRef.current.groups.length > 0) {
      setExiting(true);
    } else if (open) {
      setExiting(false);
    }
  }

  useEffect(() => {
    if (open) return;
    hasHighlightRef.current = false;
    setHighlightVisible(false);
    if (!exiting) {
      setScrollHeightPx(undefined);
      lastSnapshotRef.current = null;
      return;
    }
    const timer = window.setTimeout(() => {
      setExiting(false);
      setScrollHeightPx(undefined);
      lastSnapshotRef.current = null;
    }, exitDurationMs);
    return () => window.clearTimeout(timer);
  }, [open, exiting]);

  useLayoutEffect(() => {
    if (!open) return;
    const hostWidth = containerRef.current?.parentElement?.clientWidth ?? 0;
    const width = containerRef.current?.offsetWidth || popoverWidthPx;
    if (hostWidth > width) {
      setClampedLeft(Math.max(0, Math.min(anchorLeft, hostWidth - width)));
    } else {
      setClampedLeft(0);
    }
  }, [open, anchorLeft, layoutKey]);

  useLayoutEffect(() => {
    if (!open || !scrollRef.current || !itemsRef.current) return;
    const natural = itemsRef.current.scrollHeight;
    if (natural > 0) {
      const next = Math.min(natural, maxScrollHeightPx);
      setScrollHeightPx(current => (current === next ? current : next));
    }
  }, [open, layoutKey, statusText, errorText, emptyText]);

  useLayoutEffect(() => {
    if (!open || !selectedId || totalItems === 0) {
      hasHighlightRef.current = false;
      setHighlightVisible(false);
      return;
    }
    const row = itemRefs.current.get(selectedId);
    const highlight = highlightRef.current;
    if (!row || !highlight) {
      hasHighlightRef.current = false;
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
  }, [open, selectedId, layoutKey, totalItems, reduced]);

  const snapshot = open ? lastSnapshotRef.current : exiting ? lastSnapshotRef.current : null;
  if (!snapshot) return null;

  let flatIndex = 0;

  return (
    <div
      ref={containerRef}
      className="composer-popover"
      role={open ? "group" : undefined}
      aria-label={open ? snapshot.ariaLabel : undefined}
      aria-hidden={open ? undefined : true}
      data-reduce={reduced || undefined}
      data-state={open ? "open" : "closing"}
      data-placement={snapshot.placement}
      style={{ "--popover-x": `${open ? clampedLeft : snapshot.anchorLeft}px` } as React.CSSProperties}
    >
      <div
        ref={scrollRef}
        id={open ? id : undefined}
        className="composer-popover-scroll"
        style={scrollHeightPx ? { height: `${scrollHeightPx}px` } : undefined}
      >
        <ScrollRail mode="menu" />
        <div ref={itemsRef} className="composer-popover-items">
          {open && (
            <div
              ref={highlightRef}
              className="composer-popover-highlight"
              data-visible={highlightVisible || undefined}
              aria-hidden="true"
            />
          )}
          {snapshot.groups.length > 0 ? (
            snapshot.groups.map(group => (
              <div key={group.id} className="composer-popover-group">
                <div className="composer-popover-group-label">{group.label}</div>
                {group.items.map(item => {
                  const selected = item.id === snapshot.selectedId;
                  if (!open) {
                    return (
                      <div
                        key={item.id}
                        className="composer-popover-item"
                        data-ghost-selected={selected || undefined}
                      >
                        <span className="composer-popover-item-icon">{item.icon}</span>
                        <span className="composer-popover-item-text">
                          <span className="composer-popover-item-title">{item.title}</span>
                          {item.description && <span className="composer-popover-item-desc">{item.description}</span>}
                        </span>
                        {selected && <ReturnKeyGlyph />}
                      </div>
                    );
                  }
                  const index = flatIndex++;
                  return (
                    <button
                      key={item.id}
                      ref={node => {
                        if (node) itemRefs.current.set(item.id, node);
                        else itemRefs.current.delete(item.id);
                      }}
                      id={`${id}-${index}`}
                      type="button"
                      tabIndex={-1}
                      className="composer-popover-item"
                      aria-label={item.ariaLabel}
                      data-selected={selected}
                      onMouseEnter={() => onHighlight?.(item.id)}
                      onFocus={() => onHighlight?.(item.id)}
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
              {snapshot.errorText ? (
                <span className="composer-popover-error" role={open ? "alert" : undefined} title={snapshot.errorText}>
                  {snapshot.errorText}
                </span>
              ) : snapshot.statusText ? (
                <span className="composer-popover-status" role={open ? "status" : undefined} title={snapshot.statusText}>
                  {snapshot.statusText}
                </span>
              ) : snapshot.emptyText ? (
                <Fragment>
                  <span className="composer-popover-status" role={open ? "status" : undefined} title={snapshot.emptyText}>
                    {snapshot.emptyText}
                  </span>
                  {open && onClose && closeLabel && (
                    <Button
                      type="button"
                      variant="link" className="composer-popover-close"
                      aria-description={closeDescription}
                      onClick={onClose}
                    >
                      {closeLabel}
                    </Button>
                  )}
                </Fragment>
              ) : null}
            </div>
          )}
        </div>
      </div>
      <div className="composer-popover-footer">
        <span className="composer-popover-footer-hint" title={snapshot.footerHint}>{snapshot.footerHint}</span>
        {open && snapshot.errorText && onClose && closeLabel && (
          <Button
            type="button"
            variant="link" className="composer-popover-close"
            aria-label={closeDescription || closeLabel}
            onClick={onClose}
          >
            {closeLabel}
          </Button>
        )}
      </div>
    </div>
  );
}
