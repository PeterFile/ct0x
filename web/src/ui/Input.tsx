import { t } from "../i18n/ui";
import { useEffect, useId, useImperativeHandle, useRef, useState, type ComponentProps, type ReactNode, type Ref } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { CircleAlert, CircleCheck, X } from "lucide-react";
import { fastSpring as spring, useReduce } from "./useReduce";

export type InputSize = "sm" | "md" | "lg" | "xl";
export type InputVariant = "outline" | "filled";
export type InputValidation = "none" | "error" | "success";

export interface InputProps extends Omit<ComponentProps<"input">, "size" | "prefix"> {
  label?: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  validation?: InputValidation;
  variant?: InputVariant;
  size?: InputSize;
  leadingIcon?: ReactNode;
  prefix?: ReactNode;
  suffix?: ReactNode;
  trailing?: ReactNode;
  clearable?: boolean;
  onClear?: () => void;
  onValueChange?: (value: string) => void;
  className?: string;
}

const SIZES: Record<InputSize, { field: string; text: string; icon: string; status: number }> = {
  sm: { field: "h-8 gap-2 rounded-ui-sm px-2.5", text: "text-[13px] leading-5", icon: "[&_svg]:size-4", status: 16 },
  md: { field: "h-9 gap-2 rounded-ui-control px-3", text: "text-sm leading-5", icon: "[&_svg]:size-4", status: 16 },
  lg: { field: "h-10 gap-2 rounded-ui-control px-3", text: "text-[15px] leading-[22px]", icon: "[&_svg]:size-5", status: 20 },
  xl: { field: "h-12 gap-2.5 rounded-ui-control px-3.5", text: "text-base leading-6", icon: "[&_svg]:size-5", status: 20 },
};

function useFieldPop(scale: number) {
  const reduce = useReduce();
  const present = useIsPresent();
  if (reduce && !present) return null;
  if (reduce) return {
    initial: false,
    animate: { opacity: [1, 1], scale: [1, 1] },
    transition: { duration: 0 },
    transformTemplate: () => "none",
  };
  const pop = { opacity: 0, scale };
  return { initial: pop, animate: { opacity: 1, scale: 1 }, exit: pop, transition: spring };
}

function ClearButton({ clear, ref }: { clear: () => void; ref?: Ref<HTMLButtonElement> }) {
  const pop = useFieldPop(0.6);
  return pop && (
    <motion.button
      ref={ref}
      type="button"
      aria-label={t("清除")}
      onClick={clear}
      {...pop}
      className="grid size-6 shrink-0 place-items-center rounded-full text-fg-subtle transition-colors hover:bg-muted hover:text-fg outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]"
    >
      <X size={16} strokeWidth={1.5} />
    </motion.button>
  );
}

export function FieldPop({ scale = 0.6, ...props }: {
  children: ReactNode;
  className: string;
  layout?: boolean;
  scale?: number;
  ref?: Ref<HTMLSpanElement>;
  "aria-hidden"?: boolean;
}) {
  const pop = useFieldPop(scale);
  return pop && <motion.span {...props} {...pop} />;
}

export function Input({
  label,
  hint,
  error,
  validation = "none",
  variant = "outline",
  size = "md",
  leadingIcon,
  prefix,
  suffix,
  trailing,
  clearable = false,
  onClear,
  onValueChange,
  className = "",
  id,
  ref,
  value,
  defaultValue,
  onChange,
  disabled,
  readOnly,
  "aria-describedby": describedBy,
  "aria-invalid": invalid,
  ...rest
}: InputProps) {
  const autoId = useId();
  const inputId = id ?? autoId;
  const msgId = `${inputId}-message`;
  const okId = `${inputId}-ok`;
  const inner = useRef<HTMLInputElement>(null);
  useImperativeHandle(ref, () => inner.current as HTMLInputElement, []);
  const [hasText, setHasText] = useState(String(defaultValue ?? "").length > 0);
  const reduce = useReduce();

  useEffect(() => {
    const form = inner.current?.form;
    if (!form || !clearable || value !== undefined) return;
    const reset = () => setHasText(String(defaultValue ?? "").length > 0);
    form.addEventListener("reset", reset);
    return () => form.removeEventListener("reset", reset);
  }, [clearable, defaultValue, value]);

  const state: InputValidation = error ? "error" : validation;
  const message = error || hint;
  const s = SIZES[size];
  const interactive = !disabled && !readOnly;
  const showClear = clearable && interactive && (value === undefined ? hasText : String(value).length > 0);

  const clear = () => {
    if (value === undefined && inner.current) {
      inner.current.value = "";
      setHasText(false);
    }
    onValueChange?.("");
    onClear?.();
    inner.current?.focus();
  };

  const filled = variant === "filled" && !readOnly;
  const fill = readOnly
    ? "bg-subtle"
    : filled
      ? `bg-muted focus-within:bg-surface ${disabled ? "" : "hover:not-focus-within:bg-track"}`
      : `bg-surface ${disabled ? "" : "hover:not-focus-within:bg-subtle"}`;
  const edge = filled ? "focus-within:shadow-[var(--shadow-control)]" : "shadow-[var(--shadow-control)]";

  return (
    <div className={`ui-kit ui-field flex w-full min-w-0 flex-col ${className}`}>
      {label && (
        <label htmlFor={inputId} className={`mb-1.5 w-fit font-medium text-fg ${size === "sm" ? "text-[13px] leading-5" : "text-sm leading-5"}`}>
          {label}
        </label>
      )}

      <div
        className={`ui-text-control relative flex items-center transition-[background-color,box-shadow] duration-150 ${s.field} ${fill} ${edge} ${
          disabled ? "cursor-not-allowed opacity-50" : "cursor-text"
        }`}
        onMouseDown={(e) => {
          if (e.target === e.currentTarget && !disabled) {
            e.preventDefault();
            inner.current?.focus();
          }
        }}
      >
        {leadingIcon && <span className={`pointer-events-none flex shrink-0 text-fg-muted ${s.icon}`}>{leadingIcon}</span>}
        {prefix && <span className={`pointer-events-none shrink-0 text-fg-subtle ${s.text}`}>{prefix}</span>}

        <input
          ref={inner}
          id={inputId}
          value={value}
          defaultValue={defaultValue}
          disabled={disabled}
          readOnly={readOnly}
          aria-invalid={state === "error" || invalid}
          aria-describedby={[describedBy, message ? msgId : undefined, state === "success" ? okId : undefined].filter(Boolean).join(" ") || undefined}
          onChange={(e) => {
            if (value === undefined) setHasText(e.target.value.length > 0);
            onChange?.(e);
            onValueChange?.(e.target.value);
          }}
          className={`h-full w-full min-w-0 flex-1 bg-transparent text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed ${s.text} ${clearable ? "[&::-webkit-search-cancel-button]:hidden" : ""}`}
          spellCheck={rest.type === "email" || rest.type === "url" ? false : undefined}
          {...rest}
        />

        {suffix && <span className={`pointer-events-none shrink-0 text-fg-subtle ${s.text}`}>{suffix}</span>}

        <AnimatePresence initial={false} mode="popLayout" anchorX="right">
          {showClear && <ClearButton key="clear" clear={clear} />}
          {state !== "none" && (
            <FieldPop
              key={state}
              aria-hidden
              className={`pointer-events-none flex shrink-0 ${state === "error" ? "text-danger" : "text-success"}`}
            >
              {state === "error" ? <CircleAlert size={s.status} strokeWidth={1.5} /> : <CircleCheck size={s.status} strokeWidth={1.5} />}
            </FieldPop>
          )}
        </AnimatePresence>

        {trailing && <span className="flex shrink-0 items-center">{trailing}</span>}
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
            <p id={msgId} className={`pt-1.5 ${size === "sm" ? "text-xs leading-4" : "text-[13px] leading-5"} ${state === "error" ? "text-danger-text" : "text-fg-muted"}`}>
              {message}
            </p>
          </motion.div>
        )}
      </AnimatePresence>
      {state === "success" && (
        <span id={okId} className="sr-only">
          {t("已通过验证")}
        </span>
      )}
      {error && <span className="sr-only" role="alert">{error}</span>}
    </div>
  );
}
