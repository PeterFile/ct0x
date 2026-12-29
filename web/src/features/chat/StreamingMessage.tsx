import { useLayoutEffect, useRef, useState, type ComponentProps } from "react";
import { useReduce } from "../../ui/useReduce";
import { MessageContent } from "./MessageContent";

type TextProps = Pick<ComponentProps<typeof MessageContent>, "content" | "path" | "onPreview">;
const stepMs = 60;
const maxWaitMs = 240;
const units = typeof Intl.Segmenter === "function" ? {
  sentence: new Intl.Segmenter("zh-Hans", { granularity: "sentence" }),
  word: new Intl.Segmenter("zh-Hans", { granularity: "word" }),
  letter: new Intl.Segmenter("zh-Hans", { granularity: "grapheme" }),
} : null;
const sentenceEnd = /[。！？.!?…]["'”’）)]*\s*$/u;

function nextLength(content: string, pending: string, speed: number) {
  if (!units) return pending.length;
  if (content.length >= 120 || /^\s*(?:#{1,6}\s*)?(?:总结|摘要|小结|结论|summary\b)/i.test(content)) {
    for (const { segment } of units.sentence.segment(pending)) {
      return sentenceEnd.test(segment) || segment.endsWith("\n") ? segment.length : 0;
    }
  }
  if (content.length <= 20) return sentenceEnd.test(pending) ? pending.length : 0;
  const batch = pending.length > 32 || speed > 0.12;
  const segmenter = !batch && speed < 0.012 ? units.letter : units.word;
  const target = batch ? Math.ceil(pending.length / 3) : 1;
  for (const { index, segment } of segmenter.segment(pending)) {
    const end = index + segment.length;
    if (end >= target && segment.trim()) return end;
  }
  return pending.length;
}

function PacedMessage({ content, ...props }: TextProps) {
  const cursor = useRef({ source: content, received: 0, end: content.length, next: 0, deadline: 0 });
  const [frame, show] = useState({ text: content, tail: "" });

  useLayoutEffect(() => {
    const run = cursor.current;
    const now = performance.now();
    const previous = run.source;
    const speed = (content.length - previous.length) / Math.max(1, now - run.received);
    run.source = content;
    run.received = now;
    if (!content.startsWith(previous)) {
      run.end = content.length;
      run.next = 0;
      show({ text: content, tail: "" });
      return;
    }
    if (run.end === content.length) return;
    if (run.end === previous.length) run.deadline = now + maxWaitMs;
    let timer: number;
    function advance() {
      const time = performance.now();
      if (time >= run.next || time >= run.deadline) {
        const pending = content.slice(run.end);
        const size = time >= run.deadline ? pending.length : nextLength(content, pending, speed);
        if (size) {
          run.end += size;
          run.next = time + stepMs;
          show({ text: content.slice(0, run.end), tail: pending.slice(0, size) });
        }
      }
      if (run.end < content.length) {
        const due = run.next > time ? Math.min(run.next, run.deadline) : run.deadline;
        timer = window.setTimeout(advance, Math.ceil(due - time));
      }
    }
    advance();
    return () => window.clearTimeout(timer);
  }, [content]);

  return <MessageContent {...props} content={frame.text} streamTail={frame.tail} />;
}

export function StreamingMessage({ active, ...props }: TextProps & { active: boolean }) {
  const reduce = useReduce();
  const formatted = /[\x60\[<>@*_|~&\\]|:\/\/|www\./i.test(props.content);
  if (!active || reduce || !units || formatted) return <MessageContent {...props} />;
  return <PacedMessage {...props} />;
}
