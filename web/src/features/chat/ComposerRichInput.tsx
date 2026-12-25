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

const charAnimDurationMs = 170;
const completionCharStepMs = 26;
const maxCompletionDurationMs = 210;

function prefersReducedMotion(): boolean {
  return typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;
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
  const mirrorRef = useRef<HTMLDivElement>(null);
  const anchorRef = useRef<HTMLSpanElement>(null);
  const prevValueRef = useRef(value);
  const animCounterRef = useRef(0);
  const composingRef = useRef(false);
  const [charAnims, setCharAnims] = useState<ReadonlyMap<number, CharAnimEntry>>(() => new Map());
  const [completionReveal, setCompletionReveal] = useState<{ tokenId: string; count: number } | null>(null);
  const [freshPillId, setFreshPillId] = useState<string | null>(null);
  const [heightPx, setHeightPx] = useState<number | undefined>(undefined);

  const reduced = prefersReducedMotion();

  useEffect(() => {
    const prev = prevValueRef.current;
    prevValueRef.current = value;
    if (reduced || composingRef.current || completion) {
      if (!value) setCharAnims(new Map());
      return;
    }
    const inserted = computeInsertedCharRange(prev, value);
    if (!inserted || inserted.end - inserted.start > 4) {
      if (value.length < prev.length || !value) setCharAnims(new Map());
      return;
    }
    const batch = ++animCounterRef.current;
    const next = new Map<number, CharAnimEntry>();
    for (let i = inserted.start; i < inserted.end; i++) {
      next.set(i, { key: batch * 100 + (i - inserted.start), delayMs: (i - inserted.start) * 18 });
    }
    setCharAnims(next);
    const timer = window.setTimeout(() => {
      setCharAnims(current => {
        if (!current.size) return current;
        const retained = new Map<number, CharAnimEntry>();
        for (const [idx, entry] of current) {
          if (Math.floor(entry.key / 100) !== batch) retained.set(idx, entry);
        }
        return retained;
      });
    }, charAnimDurationMs + (inserted.end - inserted.start) * 18);
    return () => window.clearTimeout(timer);
  }, [value, reduced, completion]);

  useEffect(() => {
    if (!completion) {
      setCompletionReveal(null);
      return;
    }
    const targetToken = tokens.find(token => token.id === completion.tokenId);
    if (!targetToken || reduced) {
      setCompletionReveal(null);
      if (targetToken) {
        setFreshPillId(targetToken.id);
        onCompletionSettled?.(targetToken.id);
      }
      return;
    }
    const totalLen = targetToken.text.length;
    const startCount = Math.max(0, Math.min(completion.prefixLength, totalLen));
    const remaining = totalLen - startCount;
    if (remaining <= 0) {
      setCompletionReveal(null);
      setFreshPillId(targetToken.id);
      onCompletionSettled?.(targetToken.id);
      return;
    }

    const stepMs = Math.min(completionCharStepMs, Math.max(12, maxCompletionDurationMs / remaining));
    let rafId = 0;
    let settled = false;
    setCompletionReveal({ tokenId: targetToken.id, count: startCount });

    const tick = (now: number) => {
      if (settled) return;
      const elapsed = Math.max(0, now - completion.startedAt);
      const revealed = Math.min(totalLen, startCount + Math.floor(elapsed / stepMs) + 1);
      if (revealed >= totalLen) {
        settled = true;
        setCompletionReveal(null);
        setFreshPillId(targetToken.id);
        onCompletionSettled?.(targetToken.id);
        return;
      }
      setCompletionReveal(current =>
        current && current.tokenId === targetToken.id && current.count === revealed
          ? current
          : { tokenId: targetToken.id, count: revealed },
      );
      rafId = window.requestAnimationFrame(tick);
    };

    rafId = window.requestAnimationFrame(tick);
    return () => {
      settled = true;
      window.cancelAnimationFrame(rafId);
    };
  }, [completion, tokens, reduced, onCompletionSettled]);

  useEffect(() => {
    if (!freshPillId) return;
    const timer = window.setTimeout(() => setFreshPillId(null), 220);
    return () => window.clearTimeout(timer);
  }, [freshPillId]);

  const syncScroll = useCallback(() => {
    if (mirrorRef.current && textareaRef.current) {
      mirrorRef.current.scrollTop = textareaRef.current.scrollTop;
    }
  }, [textareaRef]);

  useLayoutEffect(() => {
    const mirror = mirrorRef.current;
    const field = textareaRef.current;
    if (!mirror || !field) return;
    const nextHeight = Math.max(28, mirror.scrollHeight);
    if (nextHeight > 28 || heightPx !== undefined) {
      setHeightPx(nextHeight);
    }
    mirror.scrollTop = field.scrollTop;
  }, [value, tokens, completionReveal, heightPx, textareaRef]);

  useLayoutEffect(() => {
    if (!activeTrigger || !onTriggerAnchor || !anchorRef.current || !mirrorRef.current) return;
    const anchor = anchorRef.current;
    const mirror = mirrorRef.current;
    const left = anchor.offsetLeft;
    const top = anchor.offsetTop - mirror.scrollTop;
    const lineHeight = anchor.offsetHeight || 24;
    onTriggerAnchor({ left, top, lineHeight });
  }, [activeTrigger, value, onTriggerAnchor]);

  const segments = useMemo(() => segmentComposerText(value, tokens), [value, tokens]);
  const triggerIndex = activeTrigger ? activeTrigger.start : -1;

  function renderTextSlice(text: string, baseIndex: number) {
    const nodes: React.ReactNode[] = [];
    let buffer = "";
    let bufferStart = baseIndex;

    const flush = () => {
      if (buffer) {
        nodes.push(<Fragment key={`t:${bufferStart}`}>{buffer}</Fragment>);
        buffer = "";
      }
    };

    for (let offset = 0; offset < text.length; offset++) {
      const absIndex = baseIndex + offset;
      const ch = text[offset];
      if (absIndex === triggerIndex) {
        flush();
        nodes.push(<span key="trigger-anchor" ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />);
        bufferStart = absIndex;
      }
      const anim = charAnims.get(absIndex);
      if (anim && !/\s/.test(ch)) {
        flush();
        nodes.push(
          <span
            key={`c:${anim.key}`}
            className="composer-char-enter"
            style={anim.delayMs ? { animationDelay: `${anim.delayMs}ms` } : undefined}
          >
            {ch}
          </span>,
        );
        bufferStart = absIndex + 1;
      } else {
        if (!buffer) bufferStart = absIndex;
        buffer += ch;
      }
    }
    flush();
    return nodes;
  }

  const isCompleting = Boolean(completionReveal);

  return (
    <div
      className="composer-rich-input"
      data-empty={!value || undefined}
      data-completing={isCompleting || undefined}
      style={heightPx ? { height: `${heightPx}px` } : undefined}
    >
      <div className="composer-rich-mirror" ref={mirrorRef} aria-hidden="true">
        {!value ? (
          <span className="composer-rich-placeholder">{placeholder}</span>
        ) : (
          <>
            {segments.map(segment => {
              if (segment.kind === "text") {
                return <Fragment key={`seg:${segment.start}`}>{renderTextSlice(segment.text, segment.start)}</Fragment>;
              }
              const { token } = segment;
              const anchorHere = triggerIndex >= token.start && triggerIndex <= token.end;
              if (completionReveal && completionReveal.tokenId === token.id) {
                const visible = token.text.slice(0, completionReveal.count);
                const lastIdx = visible.length - 1;
                return (
                  <Fragment key={token.id}>
                    {anchorHere && <span ref={anchorRef} className="composer-trigger-anchor" aria-hidden="true" />}
                    <span className="composer-token-typing">
                      {visible.slice(0, Math.max(0, lastIdx))}
                      {lastIdx >= 0 && (
                        <span key={`ct:${token.id}:${lastIdx}`} className="composer-char-enter">
                          {visible[lastIdx]}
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
