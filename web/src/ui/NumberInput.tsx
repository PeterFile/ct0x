import { getLocale } from "../i18n";
import { t } from "../i18n/ui";
import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { AnimatePresence, motion, useAnimationControls } from "motion/react";
import { Minus, Plus } from "lucide-react";
import { spring, useReduce } from "./useReduce";
import "./number-input.css";

export type NumberInputSize = "sm" | "md";
export type NumberInputVariant = "split" | "end";

export interface NumberInputProps {
  value?: number;
  defaultValue?: number;
  onValueChange?: (value: number) => void;
  min?: number;
  max?: number;
  step?: number;
  unit?: ReactNode;
  prefix?: ReactNode;
  formatOptions?: Intl.NumberFormatOptions;
  locale?: string;
  variant?: NumberInputVariant;
  size?: NumberInputSize;
  label?: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  disabled?: boolean;
  required?: boolean;
  autoFocus?: boolean;
  name?: string;
  id?: string;
  "aria-label"?: string;
  className?: string;
}

const ring = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";

const SIZES: Record<NumberInputSize, { box: string; btn: string; icon: number; text: string; pad: string }> = {
  sm: { box: "h-8 p-1 rounded-full", btn: "size-6", icon: 16, text: "text-[13px] leading-5", pad: "px-2" },
  md: { box: "h-10 p-1 rounded-full", btn: "size-8", icon: 20, text: "text-[15px] leading-[22px]", pad: "px-2.5" },
};

const symbol = (n: ReactNode) => typeof n === "string" && (n.length === 1 || /^[%°]/.test(n));

const decimalsOf = (n: number) => {
  const s = String(n);
  if (s.includes("e-")) return Number(s.split("e-")[1]);
  return s.includes(".") ? s.split(".")[1].length : 0;
};

export function NumberInput({
  value,
  defaultValue,
  onValueChange,
  min = -Infinity,
  max = Infinity,
  step = 1,
  unit,
  prefix,
  formatOptions,
  locale = getLocale(),
  variant = "split",
  size = "md",
  label,
  hint,
  error,
  disabled = false,
  required = false,
  autoFocus,
  name,
  id,
  "aria-label": ariaLabel,
  className = "",
}: NumberInputProps) {
  const uid = useId();
  const inputId = id ?? `${uid}-input`;
  const msgId = `${uid}-message`;
  const reduce = useReduce();
  const s = SIZES[size];
  const clamp = (n: number) => Math.min(max, Math.max(min, n));
  const decimals = decimalsOf(step);
  const round = (n: number) => Number(n.toFixed(Math.min(20, decimals)));

  const native = Boolean(name || required);
  const initial = defaultValue ?? (required ? undefined : clamp(0));
  const [own, setOwn] = useState(initial);
  const raw = value ?? own;
  const current = native || raw === undefined ? raw : clamp(raw);
  const [draft, setDraft] = useState<string | null>(null);
  const [validation, setValidation] = useState<"min" | "max" | "step" | "number" | "">("");
  const input = useRef<HTMLInputElement>(null);
  const arrives = useRef(false);
  const composing = useRef(false);
  const nudge = useAnimationControls();

  const fmt = new Intl.NumberFormat(locale, { maximumFractionDigits: decimals, ...formatOptions });
  const text = current === undefined ? "" : fmt.format(current);
  const parts = native ? [] : new Intl.NumberFormat(locale).formatToParts(11111.1);
  const group = parts.find((p) => p.type === "group")?.value ?? ",";
  const point = parts.find((p) => p.type === "decimal")?.value ?? ".";

  const latest = useRef(current);
  useEffect(() => {
    latest.current = current;
  });
  const hold = useRef<{ t?: ReturnType<typeof setTimeout>; i?: ReturnType<typeof setInterval> }>({});
  const stopHold = () => {
    clearTimeout(hold.current.t);
    clearInterval(hold.current.i);
    hold.current = {};
  };
  useEffect(() => {
    const owner = input.current?.form;
    const reset = () => {
      stopHold();
      setOwn(initial);
      setDraft(null);
      setValidation("");
    };
    owner?.addEventListener("reset", reset);
    return () => {
      stopHold();
      owner?.removeEventListener("reset", reset);
    };
  }, [initial, disabled]);

  useLayoutEffect(() => {
    if (reduce) {
      nudge.stop();
      nudge.set({ x: 0 });
    }
  }, [nudge, reduce]);

  const bump = () => {
    if (!reduce) nudge.start({ x: [0, -3, 3, -1.5, 0], transition: { duration: 0.32 } });
  };

  const set = (n: number) => {
    setValidation("");
    setDraft(null);
    const next = round(clamp(n));
    if (next !== n && next === latest.current) bump();
    if (next === latest.current) return false;
    latest.current = next;
    if (value === undefined) setOwn(next);
    onValueChange?.(next);
    return true;
  };

  const parse = (t: string) => {
    const clean = native ? t : t.split(group).join("").replace(point, ".").replace(/\u2212/g, "-").replace(/[^\d.-]/g, "");
    if (!clean || clean === "-" || clean === ".") return null;
    const n = Number(clean);
    return Number.isFinite(n) ? n : null;
  };

  const number = draft === null ? current : parse(draft) ?? undefined;
  const validate = (field: HTMLInputElement) => {
    const validity = field.validity;
    if (validity.valid) return;
    setValidation(validity.rangeUnderflow ? "min" : validity.rangeOverflow ? "max" : validity.stepMismatch ? "step" : "number");
  };

  const commit = (field: HTMLInputElement) => {
    if (composing.current || draft === null) return;
    if (!field.validity.valid) return validate(field);
    if (number === undefined) {
      if (!native) setDraft(null);
      return;
    }
    set(number);
    if (round(clamp(number)) !== number) bump();
  };

  const stepBy = (count: number) => {
    if (native) return set((number ?? 0) + count * step);
    if (composing.current) return false;
    if (input.current) commit(input.current);
    return set((latest.current ?? 0) + count * step);
  };

  const how = useRef<"mouse" | "tap" | "held">("mouse");
  const press = (d: 1 | -1, shift: boolean) => {
    if (disabled || (!native && composing.current)) return;
    const count = d * (shift ? 10 : 1);
    if (how.current === "mouse") stepBy(count);
    stopHold();
    hold.current.t = setTimeout(() => {
      if (input.current?.matches(":disabled")) return;
      if (how.current === "tap") {
        how.current = "held";
        stepBy(count);
      }
      hold.current.i = setInterval(() => {
        if (input.current?.matches(":disabled") || !set((latest.current ?? 0) + count * step)) stopHold();
      }, 70);
    }, 420);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (composing.current || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return;
    const k = e.key;
    const big = e.shiftKey ? 10 : 1;
    if (k === "ArrowUp" || k === "ArrowDown") {
      e.preventDefault();
      stepBy((k === "ArrowUp" ? 1 : -1) * big);
    } else if (k === "PageUp" || k === "PageDown") {
      e.preventDefault();
      stepBy(k === "PageUp" ? 10 : -10);
    } else if ((k === "Home" && Number.isFinite(min)) || (k === "End" && Number.isFinite(max))) {
      e.preventDefault();
      set(k === "Home" ? min : max);
    } else if (k === "Enter") {
      commit(e.currentTarget);
    } else if (k === "Escape" && draft !== null) {
      e.preventDefault();
      e.stopPropagation();
      setDraft(null);
      setValidation("");
    }
  };

  const invalid = Boolean(error || validation);
  const message = error || (validation === "min" ? t("请输入不小于 {0} 的数值。", min) :
    validation === "max" ? t("请输入不大于 {0} 的数值。", max) :
    validation === "step" ? step === 1 ? t("请输入整数。") : t("请按 {0} 的步长输入。", step) :
    validation === "number" ? t("请输入数值。") : hint);
  const spinValue = native ? number : current;
  const atMin = spinValue !== undefined && spinValue <= min;
  const atMax = spinValue !== undefined && spinValue >= max;
  const shown = draft ?? text;
  const valueText = native ? shown : text;
  const tap = reduce ? { scale: 1, transition: { duration: 0 } } : disabled ? undefined : { scale: 0.9 };
  const what = typeof label === "string" ? label : ariaLabel;
  const btn = `grid ${s.btn} shrink-0 touch-manipulation place-items-center rounded-full bg-surface text-fg shadow-[var(--shadow-btn-secondary)] dark:bg-raised relative after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 transition-opacity disabled:cursor-not-allowed disabled:opacity-40 ${ring}`;
  const edge = invalid ? "shadow-[0_0_0_1px_var(--danger)]" : "shadow-[var(--shadow-control)]";
  const focus = `has-[input:focus-visible]:ring-2 has-[input:focus-visible]:ring-offset-2 has-[input:focus-visible]:ring-offset-[var(--bg)] ${
    invalid ? "has-[input:focus-visible]:ring-[var(--danger)]" : "has-[input:focus-visible]:ring-[var(--select)]"
  }`;

  const stepper = (d: 1 | -1) => {
    const inactive = disabled || (d > 0 ? atMax : atMin);
    return <motion.button
      key={`${d}:${inactive}`}
      type="button"
      tabIndex={-1}
      disabled={inactive}
      whileTap={tap}
      transition={reduce ? { duration: 0 } : undefined}
      onPointerDown={(e) => {
        how.current = e.pointerType === "mouse" ? "mouse" : "tap";
        if (how.current === "tap") press(d, false);
      }}
      onMouseDown={(e) => {
        e.preventDefault();
        if (e.button === 0 && how.current === "mouse") press(d, e.shiftKey);
      }}
      onClick={(e) => {
        if (e.detail === 0 || how.current === "tap") stepBy(d);
      }}
      className={btn}
    >
      <span className="sr-only">{t(d > 0 ? "增加{0}" : "减少{0}", what ?? "").trimEnd()}</span>
      {d > 0 ? <Plus size={s.icon} strokeWidth={1.5} /> : <Minus size={s.icon} strokeWidth={1.5} />}
    </motion.button>;
  };

  const field = (
    <motion.span animate={nudge} className={`flex min-w-0 items-center ${variant === "split" ? "flex-1 justify-center" : "flex-1"} ${s.pad}`}>
      {prefix && <span className={`pointer-events-none shrink-0 text-fg-muted ${symbol(prefix) ? "mr-px" : "mr-1"} ${s.text}`}>{prefix}</span>}
      <span className={`relative inline-grid min-w-[1ch] max-w-full shrink-0 font-medium tabular-nums text-fg ${s.text}`}>
        <span aria-hidden className="truncate whitespace-pre">
          {shown || " "}
        </span>
        <input
          ref={input}
          id={inputId}
          type={native ? "number" : "text"}
          name={name}
          min={native && Number.isFinite(min) ? min : undefined}
          max={native && Number.isFinite(max) ? max : undefined}
          step={native ? step : undefined}
          required={required}
          autoFocus={autoFocus}
          inputMode={decimals > 0 || min < 0 ? "decimal" : "numeric"}
          autoComplete="off"
          spellCheck={false}
          role="spinbutton"
          aria-valuenow={spinValue}
          aria-valuemin={Number.isFinite(min) ? min : undefined}
          aria-valuemax={Number.isFinite(max) ? max : undefined}
          aria-valuetext={valueText && typeof unit === "string" ? `${valueText} ${unit}` : valueText || undefined}
          aria-label={label ? undefined : ariaLabel}
          aria-invalid={invalid || undefined}
          aria-describedby={message ? msgId : undefined}
          disabled={disabled}
          value={native ? draft ?? current ?? "" : shown}
          onChange={(e) => {
            setDraft(e.target.value);
            setValidation("");
          }}
          onInvalid={(e) => validate(e.currentTarget)}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; }}
          onKeyDown={onKeyDown}
          onBlur={e => commit(e.currentTarget)}
          onPointerDown={(e) => (arrives.current = document.activeElement !== e.currentTarget)}
          onFocus={(e) => e.target.select()}
          onMouseUp={(e) => arrives.current && e.preventDefault()}
          className={`absolute inset-y-0 left-0 w-[calc(100%+2px)] bg-transparent p-0 text-transparent caret-[var(--fg)] outline-none selection:bg-select/20 disabled:cursor-not-allowed ${
            variant === "split" ? "text-center" : ""
          }`}
        />
      </span>
      {unit && <span className={`pointer-events-none shrink-0 truncate text-fg-muted ${symbol(unit) ? "ml-px" : "ml-1"} ${s.text}`}>{unit}</span>}
    </motion.span>
  );

  return (
    <div className={`ui-kit ui-field ui-number-input flex min-w-0 w-full flex-col ${className}`}>
      {label && (
        <label htmlFor={inputId} className="mb-1.5 w-fit text-sm font-medium leading-5 text-fg">
          {label}
        </label>
      )}
      <div
        onPointerUp={stopHold}
        onPointerLeave={stopHold}
        onPointerCancel={stopHold}
        onMouseDown={(e) => {
          if (disabled || e.target === input.current) return;
          if (!(e.target as HTMLElement).closest("button")) {
            e.preventDefault();
            input.current?.focus();
          }
        }}
        className={`flex w-full items-center gap-1 bg-surface transition-[background-color,box-shadow] duration-150 ${s.box} ${edge} ${focus} ${
          disabled ? "cursor-not-allowed opacity-50" : "cursor-text hover:not-focus-within:bg-subtle"
        }`}
      >
        {variant === "split" ? (
          <>
            {stepper(-1)}
            {field}
            {stepper(1)}
          </>
        ) : (
          <>
            {field}
            {stepper(-1)}
            {stepper(1)}
          </>
        )}
      </div>
      <AnimatePresence initial={false} key={reduce ? String(Boolean(message)) : undefined}>
        {message && (
          <motion.div
            key="message"
            initial={{ opacity: 0, height: 0 }}
            animate={{ opacity: 1, height: "auto" }}
            exit={{ opacity: 0, height: 0 }}
            transition={spring}
            className="overflow-hidden"
          >
            <p id={msgId} className={`pt-1.5 text-[13px] leading-5 ${invalid ? "text-danger-text" : "text-fg-muted"}`}>
              {message}
            </p>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}
