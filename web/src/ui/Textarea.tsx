import { useEffect, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type ComponentProps, type CSSProperties, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { CircleAlert, CircleCheck } from "lucide-react";
import { fastSpring as spring, useReduce } from "./useReduce";

export type TextareaSize = "md" | "lg";
export type TextareaVariant = "outline" | "filled";
export type TextareaValidation = "none" | "error" | "success";

export interface TextareaProps extends Omit<ComponentProps<"textarea">, "size"> {
  label?: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  validation?: TextareaValidation;
  variant?: TextareaVariant;
  size?: TextareaSize;
  autoGrow?: boolean;
  minRows?: number;
  maxRows?: number;
  counter?: boolean;
  toolbar?: ReactNode;
  onValueChange?: (value: string) => void;
  className?: string;
}

const SIZES: Record<TextareaSize, { box: string; text: string; count: string; rows: number }> = {
  md: { box: "p-1", text: "text-sm leading-5", count: "text-xs leading-4", rows: 3 },
  lg: { box: "p-1.5", text: "text-[15px] leading-[22px]", count: "text-[13px] leading-5", rows: 4 },
};

export function Textarea({
  label,
  hint,
  error,
  validation = "none",
  variant = "outline",
  size = "md",
  autoGrow = true,
  minRows,
  rows: nativeRows,
  maxRows = 8,
  counter = true,
  toolbar,
  onValueChange,
  className = "",
  id,
  ref,
  value,
  defaultValue,
  onChange,
  disabled,
  readOnly,
  maxLength,
  "aria-describedby": describedBy,
  ...rest
}: TextareaProps) {
  const autoId = useId();
  const fieldId = id ?? autoId;
  const msgId = `${fieldId}-message`;
  const countId = `${fieldId}-count`;
  const inner = useRef<HTMLTextAreaElement>(null);
  useImperativeHandle(ref, () => inner.current as HTMLTextAreaElement, []);
  const [own, setOwn] = useState(String(defaultValue ?? ""));
  const current = value !== undefined ? String(value) : own;
  const reduce = useReduce();

  const s = SIZES[size];
  const rows = minRows ?? nativeRows ?? s.rows;
  const state: TextareaValidation = error ? "error" : validation;
  const message = error || hint;
  const showCount = counter && maxLength !== undefined;
  const footer = Boolean(toolbar) || showCount || state !== "none";
  const lines = (n: number) => `calc(${n}lh + ${footer ? 12 : 16}px)`;

  useEffect(() => {
    const form = inner.current?.form;
    if (!form || value !== undefined) return;
    const reset = () => setOwn(String(defaultValue ?? ""));
    form.addEventListener("reset", reset);
    return () => form.removeEventListener("reset", reset);
  }, [defaultValue, value]);

  useLayoutEffect(() => {
    const el = inner.current;
    if (!el || !autoGrow || el.style.fieldSizing !== undefined) return;
    el.style.height = "auto";
    const cs = getComputedStyle(el);
    const max = parseFloat(cs.lineHeight) * maxRows + parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
    const height = el.scrollHeight;
    el.style.height = `${Math.min(height, max)}px`;
    el.style.overflowY = height > max ? "auto" : "hidden";
    return () => {
      el.style.height = "";
      el.style.overflowY = "";
    };
  }, [current, autoGrow, maxRows, rows, size, footer]);

  const filled = variant === "filled" && !readOnly;
  const fill = readOnly
    ? "bg-subtle"
    : filled
      ? `bg-muted focus-within:bg-surface ${disabled ? "" : "hover:not-focus-within:bg-track"}`
      : `bg-surface ${disabled ? "" : "hover:not-focus-within:bg-subtle"}`;
  const edge =
    state === "error" ? "shadow-[0_0_0_1px_var(--danger)]" : filled ? "focus-within:shadow-[var(--shadow-control)]" : "shadow-[var(--shadow-control)]";
  const ring = `has-[textarea:focus-visible]:ring-2 has-[textarea:focus-visible]:ring-offset-2 has-[textarea:focus-visible]:ring-offset-[var(--bg)] ${
    state === "error" ? "has-[textarea:focus-visible]:ring-[var(--danger)]" : "has-[textarea:focus-visible]:ring-[var(--select)]"
  }`;
  const pop = reduce ? { opacity: 0 } : { opacity: 0, scale: 0.6 };

  return (
    <div className={`ui-kit ui-field flex w-full min-w-0 flex-col ${className}`}>
      {label && (
        <label htmlFor={fieldId} className="mb-1.5 w-fit text-sm font-medium leading-5 text-fg">
          {label}
        </label>
      )}

      <div
        className={`flex flex-col rounded-[14px] transition-[background-color,box-shadow] duration-150 ${s.box} ${fill} ${edge} ${ring} ${
          disabled ? "cursor-not-allowed opacity-50" : "cursor-text"
        }`}
        onMouseDown={(e) => {
          if (e.target === e.currentTarget && !disabled) {
            e.preventDefault();
            inner.current?.focus();
          }
        }}
      >
        <textarea
          ref={inner}
          id={fieldId}
          rows={rows}
          value={value}
          defaultValue={defaultValue}
          disabled={disabled}
          readOnly={readOnly}
          maxLength={maxLength}
          aria-invalid={state === "error" || undefined}
          aria-describedby={[describedBy, message ? msgId : undefined, showCount ? countId : undefined].filter(Boolean).join(" ") || undefined}
          onChange={(e) => {
            if (value === undefined) setOwn(e.target.value);
            onChange?.(e);
            onValueChange?.(e.target.value);
          }}
          className={`block w-full resize-none bg-transparent px-2 pt-2 text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed ${
            footer ? "pb-1" : "pb-2"
          } ${autoGrow ? "max-h-(--most) min-h-(--least) [field-sizing:content]" : ""} ${s.text}`}
          {...rest}
          style={autoGrow ? ({ "--least": lines(Math.min(rows, maxRows)), "--most": lines(maxRows), ...rest.style } as CSSProperties) : rest.style}
        />

        {footer && (
          <div className="pointer-events-none flex h-8 shrink-0 items-center gap-2">
            {toolbar && <div className="pointer-events-auto flex items-center gap-0.5">{toolbar}</div>}
            <div className={`ml-auto flex items-center gap-1 pr-2 tabular-nums ${s.count} ${state === "error" ? "text-danger-text" : "text-fg-subtle"}`}>
              <AnimatePresence initial={false} mode="popLayout">
                {state !== "none" && (
                  <motion.span
                    key={state}
                    aria-hidden
                    initial={pop}
                    animate={{ opacity: 1, scale: 1 }}
                    exit={pop}
                    transition={spring}
                    className={`flex ${state === "error" ? "text-danger" : "text-success"}`}
                  >
                    {state === "error" ? <CircleAlert size={16} strokeWidth={1.5} /> : <CircleCheck size={16} strokeWidth={1.5} />}
                  </motion.span>
                )}
              </AnimatePresence>
              {showCount && (
                <span id={countId} className={current.length >= maxLength ? "text-danger-text" : current.length >= maxLength * 0.9 ? "text-warning-text" : undefined}>
                  {current.length}/{maxLength}
                  <span className="sr-only"> 个字符已使用</span>
                </span>
              )}
            </div>
          </div>
        )}
      </div>

      <AnimatePresence initial={false}>
        {message && (
          <motion.div
            key="message"
            initial={reduce ? { opacity: 0 } : { opacity: 0, height: 0 }}
            animate={{ opacity: 1, height: "auto" }}
            exit={reduce ? { opacity: 0 } : { opacity: 0, height: 0 }}
            transition={spring}
            className="overflow-hidden"
          >
            <p id={msgId} className={`pt-1.5 text-[13px] leading-5 ${state === "error" ? "text-danger-text" : "text-fg-muted"}`}>
              {message}
            </p>
          </motion.div>
        )}
      </AnimatePresence>
      {error && <span className="sr-only" role="alert">{error}</span>}
      {showCount && (
        <span className="sr-only" aria-live="polite">
          {current.length >= maxLength ? "已达到字符上限" : ""}
        </span>
      )}
    </div>
  );
}
