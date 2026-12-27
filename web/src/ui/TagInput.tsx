import { useEffect, useId, useRef, useState, type ClipboardEvent, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { CircleAlert, X } from "lucide-react";
import { fastSpring as spring, useReduce } from "./useReduce";

function useOnePress(root: RefObject<HTMLElement | null>) {
  useEffect(() => {
    let last = { on: null as Element | null, here: false, at: 0, x: 0, y: 0 };
    const press = (e: globalThis.MouseEvent) => {
      if (!e.detail || !e.isTrusted) return;
      const el = e.target as Element;
      const here = !!root.current?.contains(el);
      const { on, at, x, y } = last;
      const quick = e.timeStamp - at < 500 && Math.hypot(e.clientX - x, e.clientY - y) < 20;
      if (on && (here || last.here) && quick && !on.contains(el) && !on.contains(document.elementFromPoint(x, y))) {
        e.preventDefault();
        e.stopPropagation();
      } else if (e.type === "click") {
        last = { on: el.closest("a, button, input, label, [role]") ?? el, here, at: e.timeStamp, x: e.clientX, y: e.clientY };
      }
    };
    let enter = { on: null as Element | null, here: false };
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Enter" || e.isComposing || e.keyCode === 229) return;
      const el = e.target as Element;
      const here = !!root.current?.contains(el);
      if (!e.repeat) enter = { on: el, here };
      else if ((here || enter.here) && !(el === enter.on && el.tagName === "TEXTAREA")) {
        e.preventDefault();
        e.stopPropagation();
      }
    };
    const off = new AbortController();
    const to = { capture: true, signal: off.signal };
    window.addEventListener("mousedown", press, to);
    window.addEventListener("click", press, to);
    window.addEventListener("keydown", key, to);
    return () => void setTimeout(() => off.abort(), 500);
  }, [root]);
}

export interface ChipInputSuggestion {
  value: string;
  label?: string;
  description?: string;
}

export interface ChipInputProps {
  name?: string;
  autoFocus?: boolean;
  commitOnBlur?: boolean;
  separators?: RegExp;
  allowDuplicates?: boolean;
  value?: string[];
  defaultValue?: string[];
  onValueChange?: (value: string[]) => void;
  suggestions?: ChipInputSuggestion[];
  validate?: ((value: string) => boolean) | null;
  avatars?: boolean;
  label?: ReactNode;
  placeholder?: string;
  hint?: ReactNode;
  error?: ReactNode;
  disabled?: boolean;
  "aria-label"?: string;
  className?: string;
}

const EMAIL = /^[^\s@,;<>]+@[^\s@,;<>]+\.[a-z]{2,}$/i;
const EMAILS = /[^\s<>,;"'()]+@[^\s<>,;"'()]+/g;
const icon16 = { size: 16, strokeWidth: 1.5 } as const;

function RemoveChip({ name, bad, remove }: { name: string; bad: boolean; remove: () => void }) {
  const present = useIsPresent();
  return <button
    type="button"
    aria-label={`移除 ${name}`}
    disabled={!present}
    onMouseDown={event => event.preventDefault()}
    onClick={remove}
    className={`grid size-5 shrink-0 place-items-center rounded-full outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--select)] ${bad ? "hover:bg-danger/15" : "text-fg-muted hover:bg-fg/10 hover:text-fg"}`}
  >
    <X {...icon16} />
  </button>;
}

export function ChipInput({
  name,
  autoFocus,
  commitOnBlur = true,
  separators,
  allowDuplicates = false,
  value,
  defaultValue,
  onValueChange,
  suggestions = [],
  validate,
  avatars = true,
  label,
  placeholder = "输入邮箱地址…",
  hint,
  error,
  disabled = false,
  "aria-label": ariaLabel,
  className = "",
}: ChipInputProps) {
  const root = useRef<HTMLDivElement>(null);
  useOnePress(root);
  const uid = useId();
  const inputId = `${uid}-input`;
  const listId = `${uid}-list`;
  const msgId = `${uid}-message`;
  const reduce = useReduce();
  const inputRef = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [own, setOwn] = useState<string[]>(defaultValue ?? []);
  const chips = value ?? own;
  const [text, setText] = useState("");
  const [selected, setSelected] = useState<number | null>(null);
  const [menu, setMenu] = useState(false);
  const [active, setActive] = useState(0);
  const [flash, setFlash] = useState<string | null>(null);
  const flashTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const [said, setSaid] = useState("");

  useEffect(() => () => clearTimeout(flashTimer.current), []);
  useEffect(() => {
    const form = inputRef.current?.form;
    if (!form) return;
    const reset = () => {
      if (value === undefined) setOwn(defaultValue ?? []);
      setText("");
      setSelected(null);
      setMenu(false);
      setActive(0);
      setSaid("");
    };
    form.addEventListener("reset", reset);
    return () => form.removeEventListener("reset", reset);
  }, [defaultValue, value]);

  const check = validate === undefined ? (v: string) => EMAIL.test(v) : validate;
  const valid = (v: string) => !check || check(v);
  const key = (v: string) => check === null ? v.trim() : v.trim().toLowerCase();
  const occurrences = new Map<string, number>();
  const known = new Map(suggestions.map((s) => [key(s.value), s]));
  const nameOf = (v: string) => known.get(key(v))?.label ?? v;

  const q = key(text);
  const taken = new Set(chips.map(key));
  const matches = q
    ? suggestions.filter((s) => !taken.has(key(s.value)) && (key(s.value).includes(q) || (s.label ? key(s.label).includes(q) : false))).slice(0, 5)
    : [];
  const showMenu = menu && matches.length > 0 && !disabled;
  const hot = Math.min(active, Math.max(matches.length - 1, 0));
  const invalidCount = chips.filter((c) => !valid(c)).length;
  const message = error || hint;

  const commit = (next: string[]) => {
    if (value === undefined) setOwn(next);
    onValueChange?.(next);
  };

  const add = (raw: string[], draft = "") => {
    const next = [...chips];
    const added: string[] = [];
    for (const part of raw) {
      const t = part.trim();
      if (!t) continue;
      const person = suggestions.find((s) => key(s.value) === key(t) || (s.label && key(s.label) === key(t)));
      const v = person?.value ?? t;
      if (!allowDuplicates && next.some((c) => key(c) === key(v))) {
        setFlash(key(v));
        clearTimeout(flashTimer.current);
        flashTimer.current = setTimeout(() => setFlash(null), 700);
        setSaid(`${nameOf(v)} 已添加`);
        continue;
      }
      next.push(v);
      added.push(v);
    }
    if (added.length) {
      commit(next);
      setSaid(`已添加 ${added.map(nameOf).join("、")}`);
    }
    setText(draft);
    setSelected(null);
    setActive(0);
  };

  const remove = (i: number) => {
    const v = chips[i];
    if (v === undefined) return;
    commit(chips.filter((_, j) => j !== i));
    setSaid(`已移除 ${nameOf(v)}`);
    setSelected(null);
    inputRef.current?.focus();
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (composing.current || e.nativeEvent.isComposing || e.keyCode === 229) {
      e.stopPropagation();
      return;
    }
    const el = e.currentTarget;
    const atStart = el.selectionStart === 0 && el.selectionEnd === 0;
    if (showMenu && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
      e.preventDefault();
      setActive((hot + (e.key === "ArrowDown" ? 1 : -1) + matches.length) % matches.length);
    } else if (e.key === "Enter" || e.key.length === 1 && e.key.search(separators ?? /[,;]/) >= 0) {
      if (showMenu) {
        e.preventDefault();
        add([matches[hot].value]);
      } else if (text.trim()) {
        e.preventDefault();
        add([text]);
      } else if (e.key !== "Enter") e.preventDefault();
    } else if (e.key === "Escape") {
      if (showMenu || selected !== null) {
        e.preventDefault();
        e.stopPropagation();
        setMenu(false);
        setSelected(null);
      }
    } else if ((e.key === "Backspace" || e.key === "Delete") && selected !== null) {
      e.preventDefault();
      remove(selected);
    } else if (e.key === "Backspace" && atStart && chips.length) {
      e.preventDefault();
      setSelected(chips.length - 1);
      setSaid(`${nameOf(chips[chips.length - 1])} 已选中，按退格键移除。`);
    } else if (e.key === "ArrowLeft" && atStart && chips.length) {
      e.preventDefault();
      const i = selected === null ? chips.length - 1 : Math.max(0, selected - 1);
      setSelected(i);
      setSaid(`${nameOf(chips[i])} 已选中，按退格键移除。`);
    } else if (e.key === "ArrowRight" && selected !== null) {
      e.preventDefault();
      const i = selected + 1 < chips.length ? selected + 1 : null;
      setSelected(i);
      if (i !== null) setSaid(`${nameOf(chips[i])} 已选中，按退格键移除。`);
    } else if (selected !== null && e.key.length === 1) setSelected(null);
  };

  const changeText = (next: string) => {
    const parts = next.split(separators ?? /[,;]/);
    if (parts.length > 1 && !composing.current) {
      const tail = separators ? parts.pop() : "";
      add(parts, tail);
    } else {
      setText(next);
      setActive(0);
      setSelected(null);
    }
    setMenu(true);
  };

  const onPaste = (e: ClipboardEvent<HTMLInputElement>) => {
    if (composing.current) return;
    const data = e.clipboardData.getData("text");
    if (separators) {
      if (data.search(separators) < 0) return;
      e.preventDefault();
      const { selectionStart, selectionEnd } = e.currentTarget;
      changeText(text.slice(0, selectionStart ?? text.length) + data + text.slice(selectionEnd ?? text.length));
      return;
    }
    const parts = check === null ? data.split(/[,;\n\t]+/) : (data.match(EMAILS) ?? data.split(/[\s,;]+/));
    if (parts.filter((p) => p.trim()).length < 2) return;
    e.preventDefault();
    add([...(text.trim() ? [text] : []), ...parts]);
  };

  const red = Boolean(error) || invalidCount > 0;
  const pop = reduce ? { opacity: 0 } : { opacity: 0, scale: 0.8 };

  return (
    <div ref={root} className={`ui-kit ui-field flex w-full min-w-0 flex-col ${disabled ? "opacity-50" : ""} ${className}`}>
      {name && <input type="hidden" name={name} value={[...chips, text].filter(Boolean).join("\n")} disabled={disabled} />}
      {label && (
        <label htmlFor={inputId} className="mb-1.5 w-fit text-sm font-medium leading-5 text-fg">
          {label}
        </label>
      )}

      <div className="relative">
        <div
          onMouseDown={(e) => {
            if (e.target === e.currentTarget && !disabled) {
              e.preventDefault();
              inputRef.current?.focus();
            }
          }}
          className={`flex min-h-10 w-full flex-wrap items-center gap-1.5 rounded-[14px] bg-surface p-1.5 transition-[box-shadow] duration-150 has-[input:focus-visible]:ring-2 has-[input:focus-visible]:ring-offset-2 has-[input:focus-visible]:ring-offset-[var(--bg)] ${
            red ? "shadow-[0_0_0_1px_var(--danger)] has-[input:focus-visible]:ring-[var(--danger)]" : "shadow-[var(--shadow-control)] has-[input:focus-visible]:ring-[var(--select)]"
          } ${disabled ? "cursor-not-allowed" : "cursor-text"}`}
        >
          <AnimatePresence initial={false} mode="popLayout">
            {chips.map((c, i) => {
              const name = nameOf(c);
              const bad = !valid(c);
              const occurrence = occurrences.get(c) ?? 0;
              occurrences.set(c, occurrence + 1);
              return (
                <motion.span
                  key={`${occurrence}:${c}`}
                  layout={!reduce}
                  initial={pop}
                  animate={{ opacity: 1, scale: 1 }}
                  exit={pop}
                  transition={spring}
                  className={`inline-flex h-7 min-w-0 max-w-full items-center gap-1.5 rounded-full pr-1 text-[13px] leading-5 transition-shadow duration-150 ${avatars ? "pl-0.5" : "pl-2.5"} ${
                    bad ? "bg-danger-soft text-danger-text" : "bg-muted text-fg"
                  } ${selected === i ? "shadow-[0_0_0_2px_var(--select)]" : flash === key(c) ? "shadow-[0_0_0_2px_var(--track-strong)]" : ""}`}
                >
                  {avatars && (
                    <span aria-hidden className="grid size-6 shrink-0 place-items-center rounded-full bg-surface text-[12px] font-medium shadow-[var(--shadow-hairline)]">
                      {bad ? <CircleAlert {...icon16} /> : name.trim().charAt(0).toUpperCase()}
                    </span>
                  )}
                  <span className="truncate">{name}</span>
                  {bad && <span className="sr-only">，{validate ? "格式无效" : "邮箱地址无效"}</span>}
                  {!disabled && <RemoveChip name={name} bad={bad} remove={() => remove(i)} />}
                </motion.span>
              );
            })}
          </AnimatePresence>

          <input
            ref={inputRef}
            id={inputId}
            type="text"
            role={suggestions.length ? "combobox" : undefined}
            autoFocus={autoFocus}
            autoComplete="off"
            aria-label={ariaLabel}
            aria-expanded={suggestions.length ? showMenu : undefined}
            aria-controls={showMenu ? listId : undefined}
            aria-autocomplete={suggestions.length ? "list" : undefined}
            aria-activedescendant={showMenu ? `${uid}-option-${hot}` : undefined}
            aria-invalid={red || undefined}
            aria-describedby={message ? msgId : undefined}
            disabled={disabled}
            value={text}
            placeholder={placeholder}
            onChange={(e) => changeText(e.currentTarget.value)}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={e => {
              composing.current = false;
              changeText(e.currentTarget.value);
            }}
            onKeyDown={onKeyDown}
            onPaste={onPaste}
            onFocus={() => setMenu(true)}
            onBlur={() => {
              setMenu(false);
              setSelected(null);
              if (commitOnBlur && text.trim() && !composing.current) add([text]);
            }}
            className="h-7 w-full min-w-[min(120px,100%)] flex-1 bg-transparent px-1.5 text-[14px] leading-5 text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed"
          />
        </div>

        <AnimatePresence>
          {showMenu && (
            <motion.div
              initial={reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: -4 }}
              animate={{ opacity: 1, scale: 1, y: 0 }}
              exit={reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: -4, transition: { duration: 0.12 } }}
              transition={spring}
              onMouseDown={(e) => e.preventDefault()}
              className="absolute inset-x-0 top-[calc(100%+6px)] z-30 origin-top rounded-[16px] bg-surface p-1.5 shadow-[var(--shadow-overlay)]"
            >
              <div role="listbox" id={listId} aria-label="建议" className="flex flex-col gap-0.5">
                {matches.map((s, i) => (
                  <div
                    key={s.value}
                    id={`${uid}-option-${i}`}
                    role="option"
                    aria-selected={i === hot}
                    onPointerMove={() => i !== hot && setActive(i)}
                    onClick={() => add([s.value])}
                    className={`flex cursor-pointer items-center gap-2.5 rounded-[12px] px-2 py-1.5 transition-colors ${i === hot ? "bg-fg/5" : ""}`}
                  >
                    {avatars && (
                      <span aria-hidden className="grid size-7 shrink-0 place-items-center rounded-full bg-muted text-[12px] font-medium text-fg">
                        {(s.label ?? s.value).trim().charAt(0).toUpperCase()}
                      </span>
                    )}
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-[14px] leading-5 text-fg">{s.label ?? s.value}</span>
                      {(s.description ?? (s.label ? s.value : undefined)) && (
                        <span className="block truncate text-[13px] leading-[18px] text-fg-muted">{s.description ?? s.value}</span>
                      )}
                    </span>
                  </div>
                ))}
              </div>
            </motion.div>
          )}
        </AnimatePresence>
      </div>

      {message && (
        <p id={msgId} className={`pt-1.5 text-[13px] leading-5 ${error ? "text-danger-text" : "text-fg-muted"}`}>
          {message}
        </p>
      )}
      <span aria-live="polite" className="sr-only">
        {said}
      </span>
    </div>
  );
}
