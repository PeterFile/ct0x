import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ChangeEvent, ClipboardEvent, CompositionEvent, KeyboardEvent, RefObject } from "react";
import {
  computeInsertedCharRange,
  segmentComposerText,
  type ComposerToken,
  type ComposerTrigger,
} from "./composerTokens";
import "./composer-rich-input.css";

export interface ComposerCompletionAnimation {
  tokenId: string;
  prefixLength: number;
  startedAt: number;
}

interface CharAnimEntry {
  key: number;
  delayMs: number;
}

interface CodePointSlice {
  ch: string;
  start: number;
  end: number;
}

const charAnimDurationMs = 170;
const completionCharStepMs = 26;
const maxCompletionDurationMs = 210;
const minInputHeightPx = 28;
const fallbackMaxHeightPx = 256;

function prefersReducedMotion(): boolean {
  return typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function splitCodePoints(text: string): CodePointSlice[] {
  const result: CodePointSlice[] = [];
  for (let i = 0; i < text.length; ) {
    const cp = text.codePointAt(i)!;
    const step = cp > 0xffff ? 2 : 1;
    result.push({ ch: text.slice(i, i + step), start: i, end: i + step });
    i += step;
  }
  return result;
}

function snapToCodePointBoundary(text: string, utf16Offset: number): number {
  const clamped = Math.max(0, Math.min(utf16Offset, text.length));
  if (clamped === 0 || clamped === text.length) return clamped;
  const prev = text.charCodeAt(clamped - 1);
  const curr = text.charCodeAt(clamped);
  if (prev >= 0xd800 && prev <= 0xdbff && curr >= 0xdc00 && curr <= 0xdfff) {
    return clamped + 1;
  }
  return clamped;
}

export function ComposerRichInput({
  textareaRef,
  value,
  placeholder,
  ariaLabel,
  ariaDescription,
  ariaControls,
  ariaActiveDescendant,
  tokens,
  activeTrigger,
  completion,
  onCompletionSettled,
  onTriggerAnchor,
  onChange,
  onKeyDown,
  onPaste,
  onCompositionStart,
  onCompositionEnd,
  onSelect,
}: {
  textareaRef: RefObject<HTMLTextAreaElement | null>;
  value: string;
  placeholder: string;
  ariaLabel: string;
  ariaDescription?: string;
  ariaControls?: string;
  ariaActiveDescendant?: string;
  tokens: readonly ComposerToken[];
  activeTrigger?: ComposerTrigger | null;
  completion?: ComposerCompletionAnimation | null;
  onCompletionSettled?: (tokenId: string) => void;
  onTriggerAnchor?: (anchor: { left: number; top: number; lineHeight: number }) => void;
  onChange: (event: ChangeEvent<HTMLTextAreaElement>) => void;
  onKeyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
  onPaste?: (event: ClipboardEvent<HTMLTextAreaElement>) => void;
  onCompositionStart?: (event: CompositionEvent<HTMLTextAreaElement>) => void;
  onCompositionEnd?: (event: CompositionEvent<HTMLTextAreaElement>) => void;
  onSelect?: () => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
  const mirrorRef = useRef<HTMLDivElement>(null);
  const anchorRef = useRef<HTMLSpanElement>(null);
  const prevValueRef = useRef(value);
  const animCounterRef = useRef(0);
  const charTimerRef = useRef<number | undefined>(undefined);
  const composingRef = useRef(false);
  const onSettledRef = useRef(onCompletionSettled);
  onSettledRef.current = onCompletionSettled;
  const [charAnims, setCharAnims] = useState<ReadonlyMap<number, CharAnimEntry>>(() => new Map());
  const [completionReveal, setCompletionReveal] = useState<{ key: string; tokenId: string; count: number } | null>(null);
  const [settledCompletionKey, setSettledCompletionKey] = useState<string | null>(null);
  const [freshPillId, setFreshPillId] = useState<string | null>(null);
  const [heightPx, setHeightPx] = useState<number | undefined>(undefined);
  const [scrollbarInset, setScrollbarInset] = useState(0);
  const [resizeTick, setResizeTick] = useState(0);

  const reduced = prefersReducedMotion();

  const completionToken = useMemo(
    () => (completion ? tokens.find(token => token.id === completion.tokenId) : undefined),
    [completion, tokens],
  );
  const completionKey = completion && completionToken
    ? `${completion.tokenId}:${completion.prefixLength}:${completion.startedAt}:${completionToken.text}`
    : null;
  const completionStartCount = useMemo(() => {
    if (!completion || !completionToken) return 0;
    return snapToCodePointBoundary(completionToken.text, completion.prefixLength);
  }, [completion, completionToken]);
  const completionNeedsReveal = Boolean(
    completionKey &&
    completionToken &&
    !reduced &&
    settledCompletionKey !== completionKey &&
    completionStartCount < completionToken.text.length,
  );

  const activeCompletionReveal = completionNeedsReveal && completionToken
    ? completionReveal?.key === completionKey
      ? completionReveal
      : { key: completionKey!, tokenId: completionToken.id, count: completionStartCount }
    : null;

  useEffect(() => {
    return () => {
      if (charTimerRef.current !== undefined) window.clearTimeout(charTimerRef.current);
    };
  }, []);

  useEffect(() => {
    const prev = prevValueRef.current;
    prevValueRef.current = value;
    const clearAnims = () => {
      if (charTimerRef.current !== undefined) {
        window.clearTimeout(charTimerRef.current);
        charTimerRef.current = undefined;
      }
      setCharAnims(current => (current.size ? new Map() : current));
    };
    if (reduced || composingRef.current || completion) {
      clearAnims();
      return;
    }
    const inserted = computeInsertedCharRange(prev, value);
    if (!inserted) {
      clearAnims();
      return;
    }
    const insertedPoints = splitCodePoints(value.slice(inserted.start, inserted.end));
    if (insertedPoints.length === 0 || insertedPoints.length > 4) {
      clearAnims();
      return;
    }
    if (charTimerRef.current !== undefined) {
      window.clearTimeout(charTimerRef.current);
    }
    const batch = ++animCounterRef.current;
    const next = new Map<number, CharAnimEntry>();
    insertedPoints.forEach((point, index) => {
      next.set(inserted.start + point.start, { key: batch * 100 + index, delayMs: index * 18 });
    });
    setCharAnims(next);
    charTimerRef.current = window.setTimeout(() => {
      charTimerRef.current = undefined;
      setCharAnims(current => {
        if (!current.size) return current;
        const retained = new Map<number, CharAnimEntry>();
        for (const [idx, entry] of current) {
          if (Math.floor(entry.key / 100) !== batch) retained.set(idx, entry);
        }
        return retained;
      });
    }, charAnimDurationMs + insertedPoints.length * 18);
  }, [value, reduced, completion]);

  const completionTokenId = completionToken?.id;
  const completionTokenText = completionToken?.text;
  const completionStartedAt = completion?.startedAt ?? 0;

  useEffect(() => {
    if (!completionKey || !completionTokenId || completionTokenText === undefined) {
      setCompletionReveal(null);
      return;
    }
    const codePoints = splitCodePoints(completionTokenText);
    const startPointIndex = codePoints.findIndex(point => point.start >= completionStartCount);
    const totalPoints = codePoints.length;
    const remainingPoints = startPointIndex < 0 ? 0 : totalPoints - startPointIndex;

    if (reduced || remainingPoints <= 0) {
      setCompletionReveal(null);
      setSettledCompletionKey(completionKey);
      setFreshPillId(completionTokenId);
      onSettledRef.current?.(completionTokenId);
      return;
    }

    const stepMs = Math.min(completionCharStepMs, Math.max(12, maxCompletionDurationMs / remainingPoints));
    let rafId = 0;
    let settled = false;
    let clockOrigin: number | null = null;
    setCompletionReveal({ key: completionKey, tokenId: completionTokenId, count: completionStartCount });

    const tick = (now: number) => {
      if (settled) return;
      if (clockOrigin === null) {
        clockOrigin = completionStartedAt <= now && now - completionStartedAt < 250 ? completionStartedAt : now;
      }
      const elapsed = Math.max(0, now - clockOrigin);
      const revealedPoints = Math.min(totalPoints, startPointIndex + Math.floor(elapsed / stepMs) + 1);
      if (revealedPoints >= totalPoints) {
        settled = true;
        setCompletionReveal(null);
        setSettledCompletionKey(completionKey);
        setFreshPillId(completionTokenId);
        onSettledRef.current?.(completionTokenId);
        return;
      }
      const revealedOffset = codePoints[revealedPoints - 1].end;
      setCompletionReveal(current =>
        current && current.key === completionKey && current.count === revealedOffset
          ? current
          : { key: completionKey, tokenId: completionTokenId, count: revealedOffset },
      );
      rafId = window.requestAnimationFrame(tick);
    };

    rafId = window.requestAnimationFrame(tick);
    return () => {
      settled = true;
      window.cancelAnimationFrame(rafId);
    };
  }, [completionKey, completionTokenId, completionTokenText, completionStartCount, completionStartedAt, reduced]);

  useEffect(() => {
    if (!freshPillId) return;
    const timer = window.setTimeout(() => setFreshPillId(null), 220);
    return () => window.clearTimeout(timer);
  }, [freshPillId]);

  useEffect(() => {
    const root = rootRef.current;
    if (!root || typeof ResizeObserver === "undefined") return;
    let lastWidth = root.clientWidth;
    const observer = new ResizeObserver(entries => {
      const nextWidth = entries?.[0]?.contentRect?.width ?? root.clientWidth;
      if (Math.abs(nextWidth - lastWidth) > 0.5) {
        lastWidth = nextWidth;
        setResizeTick(tick => tick + 1);
      }
    });
    observer.observe(root);
    return () => observer.disconnect();
  }, []);

  const syncScroll = useCallback(() => {
    if (mirrorRef.current && textareaRef.current) {
      mirrorRef.current.scrollTop = textareaRef.current.scrollTop;
    }
  }, [textareaRef]);

  useLayoutEffect(() => {
    const mirror = mirrorRef.current;
    const field = textareaRef.current;
    if (!mirror || !field) return;
    const gutter = Math.max(0, field.offsetWidth - field.clientWidth);
    if (gutter !== scrollbarInset) {
      setScrollbarInset(gutter);
    }
    const parsedMax = typeof window !== "undefined" && typeof window.getComputedStyle === "function"
      ? Number.parseFloat(window.getComputedStyle(mirror).maxHeight)
      : Number.NaN;
    const maxHeight = Number.isFinite(parsedMax) && parsedMax > minInputHeightPx ? parsedMax : fallbackMaxHeightPx;
    const naturalHeight = Math.max(minInputHeightPx, mirror.scrollHeight);
    const nextHeight = Math.min(naturalHeight, maxHeight);
    if (nextHeight > minInputHeightPx || heightPx !== undefined) {
      setHeightPx(current => (current === nextHeight ? current : nextHeight));
    }
    mirror.scrollTop = field.scrollTop;
  }, [value, tokens, activeCompletionReveal, heightPx, scrollbarInset, resizeTick, textareaRef]);

  useLayoutEffect(() => {
    if (!activeTrigger || !onTriggerAnchor || !anchorRef.current || !mirrorRef.current) return;
    const anchor = anchorRef.current;
    const mirror = mirrorRef.current;
    const left = anchor.offsetLeft;
    const top = anchor.offsetTop - mirror.scrollTop;
    const lineHeight = anchor.offsetHeight || 24;
    onTriggerAnchor({ left, top, lineHeight });
  }, [activeTrigger, value, resizeTick, onTriggerAnchor]);

  const segments = useMemo(() => segmentComposerText(value, tokens), [value, tokens]);
  const triggerIndex = activeTrigger ? activeTrigger.start : -1;

  function renderTextSlice(text: string, baseIndex: number) {
    const nodes: React.ReactNode[] = [];
    const points = splitCodePoints(text);
    let buffer = "";
    let bufferStart = baseIndex;

    const flush = () => {
      if (buffer) {
        nodes.push(<Fragment key={`t:${bufferStart}`}>{buffer}</Fragment>);
        buffer = "";
      }
    };

    for (const point of points) {
      const absStart = baseIndex + point.start;
      if (absStart === triggerIndex) {
        flush();
        nodes.push(<span key="trigger-anchor" ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />);
        bufferStart = absStart;
      }
      const anim = charAnims.get(absStart);
      if (anim && !/\s/.test(point.ch)) {
        flush();
        nodes.push(
          <span
            key={`c:${anim.key}`}
            className="composer-char-enter"
            style={anim.delayMs ? { animationDelay: `${anim.delayMs}ms` } : undefined}
          >
            {point.ch}
          </span>,
        );
        bufferStart = baseIndex + point.end;
      } else {
        if (!buffer) bufferStart = absStart;
        buffer += point.ch;
      }
    }
    flush();
    return nodes;
  }

  const isCompleting = Boolean(activeCompletionReveal);

  return (
    <div
      ref={rootRef}
      className="composer-rich-input"
      data-empty={!value || undefined}
      data-completing={isCompleting || undefined}
      style={heightPx ? { height: `${heightPx}px` } : undefined}
    >
      <div
        className="composer-rich-mirror"
        ref={mirrorRef}
        aria-hidden="true"
        style={scrollbarInset ? { paddingRight: `${4 + scrollbarInset}px` } : undefined}
      >
        {!value ? (
          <span className="composer-rich-placeholder">{placeholder}</span>
        ) : (
          <>
            {segments.map(segment => {
              if (segment.kind === "text") {
                return <Fragment key={`seg:${segment.start}`}>{renderTextSlice(segment.text, segment.start)}</Fragment>;
              }
              const { token } = segment;
              const anchorHere = triggerIndex >= token.start && triggerIndex < token.end;
              if (activeCompletionReveal && activeCompletionReveal.tokenId === token.id) {
                const safeCount = snapToCodePointBoundary(token.text, activeCompletionReveal.count);
                const visiblePoints = splitCodePoints(token.text.slice(0, safeCount));
                const animateLast = safeCount > completionStartCount && visiblePoints.length > 0;
                const lastPoint = animateLast ? visiblePoints.at(-1) : undefined;
                const leading = lastPoint ? token.text.slice(0, lastPoint.start) : token.text.slice(0, safeCount);
                return (
                  <Fragment key={token.id}>
                    {anchorHere && <span ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />}
                    <span className="composer-token-typing">
                      {leading}
                      {lastPoint && (
                        <span key={`ct:${token.id}:${lastPoint.start}`} className="composer-char-enter">
                          {lastPoint.ch}
                        </span>
                      )}
                    </span>
                  </Fragment>
                );
              }
              return (
                <Fragment key={token.id}>
                  {anchorHere && <span ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />}
                  <span
                    className={freshPillId === token.id ? "composer-token composer-token-enter" : "composer-token"}
                    data-kind={token.kind}
                  >
                    {token.text}
                  </span>
                </Fragment>
              );
            })}
            {triggerIndex === value.length && (
              <span ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />
            )}
            {value.endsWith("\n") && "\u200b"}
          </>
        )}
      </div>
      <textarea
        ref={textareaRef}
        className="composer-rich-field"
        aria-label={ariaLabel}
        aria-description={ariaDescription}
        aria-controls={ariaControls}
        aria-activedescendant={ariaActiveDescendant}
        value={value}
        placeholder={placeholder}
        rows={1}
        onScroll={syncScroll}
        onSelect={onSelect}
        onKeyDown={onKeyDown}
        onPaste={onPaste}
        onCompositionStart={event => {
          composingRef.current = true;
          onCompositionStart?.(event);
        }}
        onCompositionEnd={event => {
          composingRef.current = false;
          onCompositionEnd?.(event);
        }}
        onChange={onChange}
      />
    </div>
  );
}
