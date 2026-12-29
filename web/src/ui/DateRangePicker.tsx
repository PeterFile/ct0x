import { getLocale } from "../i18n";
import { t } from "../i18n/ui";
import { useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { CalendarDays, ChevronDown, ChevronLeft, ChevronRight } from "lucide-react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { fastSpring, spring, useReduce } from "./useReduce";
import "./date-range-picker.css";

export type DateRange = { from: string; to: string };

export type DateRangePickerProps = {
  label: string;
  locale?: string;
  today?: string;
  min?: string;
  max?: string;
  disabled?: boolean;
  isDateDisabled?: (day: string) => boolean;
  marks?: Record<string, { label: string; tone?: "warning" }>;
  className?: string;
} & (
  | { mode: "single"; value: string; onChange: (day: string) => void }
  | { mode: "range"; value: DateRange; onChange: (range: DateRange) => void }
);

type CalendarState = {
  cursor: string;
  start?: string;
  preview?: string;
  direction?: number;
  exit?: "cancel" | "select";
};

export function validDay(value: string | null | undefined): value is string {
  if (!value || !/^\d{4}-\d{2}-\d{2}$/.test(value) || value.startsWith("0000")) return false;
  const day = new Date(value);
  return Number.isFinite(day.getTime()) && day.toISOString().slice(0, 10) === value;
}

export function localDay(offset = 0) {
  const now = new Date();
  now.setDate(now.getDate() + offset);
  return [now.getFullYear(), now.getMonth() + 1, now.getDate()].map(n => String(n).padStart(2, "0")).join("-");
}

function ordered(a: string, b: string) {
  return a <= b ? { from: a, to: b } : { from: b, to: a };
}

function lastDate(day: Date) {
  const last = new Date(day);
  last.setUTCMonth(last.getUTCMonth() + 1, 0);
  return last.getUTCDate();
}

function shift(day: string, days: number, months = 0) {
  const date = new Date(day);
  if (months) {
    const number = date.getUTCDate();
    date.setUTCMonth(date.getUTCMonth() + months, 1);
    date.setUTCDate(Math.min(number, lastDate(date)));
  }
  date.setUTCDate(date.getUTCDate() + days);
  return date.getUTCFullYear() < 1 || date.getUTCFullYear() > 9999 ? "" : date.toISOString().slice(0, 10);
}

function formatters(locale: string) {
  const format = (options: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(locale, { timeZone: "UTC", ...options });
  const weekday = format({ weekday: "narrow" });
  return {
    month: format({ year: "numeric", month: "long" }),
    day: format({ month: "short", day: "numeric" }),
    single: format({ month: "short", day: "numeric", weekday: "short" }),
    full: format({ year: "numeric", month: "short", day: "numeric" }),
    weekdays: Array.from({ length: 7 }, (_, i) => weekday.format(Date.UTC(2023, 0, i + 1))),
  };
}

function focusDay(menu: HTMLElement, page: HTMLElement) {
  const target = page.querySelector<HTMLButtonElement>('button[tabindex="0"]') ?? menu;
  target.focus({ preventScroll: true });
  if (menu.scrollHeight <= menu.clientHeight) return;
  const bounds = menu.getBoundingClientRect();
  const cell = target.getBoundingClientRect();
  if (cell.top < bounds.top) menu.scrollTop -= bounds.top - cell.top;
  if (cell.bottom > bounds.bottom) menu.scrollTop += cell.bottom - bounds.bottom;
}

function MonthSlide({ children, direction, cursor }: { children: ReactNode; direction: number; cursor?: string }) {
  const present = useIsPresent();
  const reduce = useReduce();
  const slide = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const page = slide.current;
    const menu = page?.closest<HTMLElement>('[role="dialog"]');
    if (!page || !menu || !present || !cursor || menu.querySelector("header button:focus:enabled")) return;
    focusDay(menu, page);
  }, [present, cursor]);
  return <motion.div ref={slide} className="ui-date-slide" aria-hidden={!present} inert={!present}
    initial={reduce ? false : { x: direction * 56, opacity: 0 }} animate={{ x: 0, opacity: 1 }} exit="leave"
    variants={{ leave: (sign: number) => ({ x: -sign * 56, opacity: 0, transition: { duration: 0.13 } }) }}
    transition={{ ...fastSpring, opacity: { duration: 0.12 } }}>{children}</motion.div>;
}

export function DateRangePicker(props: DateRangePickerProps) {
  const {
    label, locale = getLocale(), isDateDisabled, marks, disabled, className = "",
  } = props;
  const today = validDay(props.today) ? props.today : localDay();
  const min = validDay(props.min) ? props.min : "0001-01-01";
  const max = validDay(props.max) ? props.max : "9999-12-31";
  const id = useId();
  const reduce = useReduce();
  const trigger = useRef<HTMLButtonElement>(null);
  const popover = useRef<HTMLDivElement>(null);
  const [calendar, setCalendar] = useState<CalendarState>();
  const open = !!calendar && !calendar.exit && !disabled;
  const format = useMemo(() => formatters(locale), [locale]);
  const { from, to } = props.mode === "single" ? { from: props.value, to: props.value } : props.value;
  const start = calendar?.start;
  const first = start || from;
  const last = start ? "" : to;
  const crossYear = first && last && first.slice(0, 4) !== last.slice(0, 4);
  const short = crossYear ? format.full : format.day;
  const caption = props.mode === "single" ? validDay(first) ? format.single.format(new Date(first)) : t("选择日期") :
    !first && !last ? t("选择日期范围") :
      `${validDay(first) ? short.format(new Date(first)) : "…"} – ${validDay(last) ? short.format(new Date(last)) : "…"}`;

  function close(restore: boolean, exit: CalendarState["exit"] = "cancel") {
    if (restore) trigger.current?.focus({ preventScroll: true });
    setCalendar(current => !current || reduce ? undefined : { cursor: current.cursor, exit });
  }

  function show() {
    const day = validDay(from) ? from : validDay(to) ? to : today;
    setCalendar({ cursor: day < min ? min : day > max ? max : day });
  }

  useLayoutEffect(() => {
    setCalendar(current => current?.exit ? current : undefined);
  }, [from, to, disabled, props.mode]);

  useLayoutEffect(() => {
    const button = trigger.current;
    const menu = popover.current;
    if (!button || !menu || !open) return;
    if (typeof menu.showPopover === "function") {
      menu.setAttribute("popover", "manual");
      menu.showPopover();
    }
    const position = () => {
      const rect = button.getBoundingClientRect();
      const below = window.innerHeight - rect.bottom - 14;
      const above = below < menu.scrollHeight && rect.top - 14 > below;
      const available = above ? rect.top - 14 : below;
      menu.style.maxHeight = Math.min(window.innerHeight - 16, Math.max(160, available)) + "px";
      const width = menu.offsetWidth;
      const height = menu.offsetHeight;
      const top = above ? rect.top - height - 6 : rect.bottom + 6;
      menu.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)) + "px";
      menu.style.top = Math.max(8, Math.min(top, window.innerHeight - height - 8)) + "px";
      menu.style.transformOrigin = above ? "bottom left" : "top left";
    };
    const outside = (event: Event) => {
      if (event.target instanceof Node && !menu.contains(event.target) && !button.contains(event.target)) close(false);
    };
    const dismiss = () => close(false);
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(position) : undefined;
    observer?.observe(menu);
    observer?.observe(button);
    position();
    focusDay(menu, menu);
    const events = new AbortController();
    const options = { signal: events.signal, capture: true };
    window.addEventListener("pointerdown", outside, options);
    window.addEventListener("focusin", outside, options);
    window.addEventListener("popstate", dismiss, options);
    window.addEventListener("resize", position, options);
    window.addEventListener("scroll", position, options);
    return () => {
      events.abort();
      observer?.disconnect();
    };
  }, [open, reduce]);

  function blocked(day: string) {
    return day < min || day > max || !!isDateDisabled?.(day);
  }

  function select(day: string) {
    if (props.mode === "single") props.onChange(day);
    else if (start) props.onChange(ordered(start, day));
    else {
      setCalendar({ cursor: day, start: day });
      return;
    }
    close(true, "select");
  }

  function escape(event: KeyboardEvent) {
    if (!open || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    close(true);
  }

  function renderCalendar(current: CalendarState) {
    const { cursor, preview, direction = 0, exit } = current;
    const month = cursor.slice(0, 7);
    const offset = new Date(month + "-01").getUTCDay();
    const days = Array.from({ length: lastDate(new Date(cursor)) }, (_, i) => month + "-" + String(i + 1).padStart(2, "0"));
    const focus = blocked(cursor) ? days.find(day => day > cursor && !blocked(day)) ??
      [...days].reverse().find(day => day < cursor && !blocked(day)) : cursor;
    const monthAnchor = start && focus ? focus : cursor;
    const before = shift(days[0], -1);
    const after = shift(days[days.length - 1], 1);
    const end = preview === cursor ? focus : preview;
    const range = start ? ordered(start, end || start) : { from, to };
    const isPreview = !!start && !!end && start !== end;
    const title = format.month.format(new Date(cursor));
    function move(day: string) {
      if (!day || day.slice(0, 7) < min.slice(0, 7) || day.slice(0, 7) > max.slice(0, 7)) return;
      const next = day < min ? min : day > max ? max : day;
      setCalendar({ cursor: next, direction: day < cursor ? -1 : 1, start, preview: start ? next : undefined });
    }
    function keyDown(event: KeyboardEvent) {
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.altKey || event.ctrlKey || event.metaKey) return;
      const page = event.key === "PageDown" ? 1 : event.key === "PageUp" ? -1 : 0;
      if (page) {
        event.preventDefault();
        move(shift(focus ?? cursor, 0, page * (event.shiftKey ? 12 : 1)));
        return;
      }
      if (!focus || event.shiftKey) return;
      const weekday = new Date(focus).getUTCDay();
      const distances: Record<string, number> = {
        ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7, Home: -weekday, End: 6 - weekday,
      };
      const distance = distances[event.key];
      if (distance === undefined) return;
      event.preventDefault();
      const edge = event.key === "Home" || event.key === "End";
      const step = edge ? event.key === "Home" ? 1 : -1 : distance;
      let day = shift(focus, distance);
      for (let i = 0; day && i < (edge ? 7 : 31); i++) {
        if (!blocked(day)) return move(day);
        day = shift(day, step);
      }
    }
    const slide = (children: ReactNode, activeDay?: string) => {
      const page = <MonthSlide key={month} direction={direction} cursor={activeDay}>{children}</MonthSlide>;
      return reduce ? page : <AnimatePresence initial={false} custom={direction}>{page}</AnimatePresence>;
    };
    return <motion.div ref={popover} id={id} role="dialog" aria-label={label} aria-hidden={!open} inert={!open}
      className="ui-kit ui-date-popover" tabIndex={-1} onKeyDown={escape}
      aria-description={t("方向键移动日期，Page Up 和 Page Down 翻月，Esc 取消。")}
      initial={reduce ? false : { opacity: 0, scale: 0.96, y: -4 }}
      animate={exit ? { opacity: 0, scale: 0.96, y: -4 } : { opacity: 1, scale: 1, y: 0 }}
      transition={exit ? { duration: 0.11, delay: exit === "select" && props.mode === "range" ? 0.22 : 0 } :
        { ...spring, opacity: { duration: 0.15 } }}
      onAnimationComplete={() => { if (exit) setCalendar(value => value?.exit ? undefined : value); }}>
      <header>
        <div className="ui-date-month" aria-live="polite">{slide(title)}</div>
        <button type="button" aria-label={t("上个月")} disabled={!before || before < min}
          onClick={() => move(shift(monthAnchor, 0, -1))}><ChevronLeft aria-hidden size={18} strokeWidth={1.6} /></button>
        <button type="button" aria-label={t("下个月")} disabled={!after || after > max}
          onClick={() => move(shift(monthAnchor, 0, 1))}><ChevronRight aria-hidden size={18} strokeWidth={1.6} /></button>
      </header>
      <div className="ui-date-week" aria-hidden>{format.weekdays.map((day, index) => <span key={index}>{day}</span>)}</div>
      <div className="ui-date-pages" role="group" aria-label={title} onKeyDown={keyDown}
        onPointerLeave={() => { if (preview) setCalendar({ ...current, preview: undefined }); }}>
        {slide(<div className="ui-date-days">
          {days.map((day, index) => {
            const selected = day === first || day === last;
            const between = !!range.from && day >= range.from && day <= range.to && range.from !== range.to;
            const column = (offset + index) % 7;
            const mark = marks?.[day];
            const unavailable = blocked(day);
            return <button key={day} type="button"
              style={index ? undefined : { gridColumnStart: offset + 1 }}
              aria-label={day} aria-description={mark?.label} aria-current={day === today ? "date" : undefined}
              aria-pressed={selected || (between && !isPreview)} tabIndex={day === focus ? 0 : -1} disabled={unavailable}
              data-span={between ? isPreview ? "preview" : "selected" : undefined}
              data-first={between && (day === range.from || column === 0 || !index) || undefined}
              data-last={between && (day === range.to || column === 6 || index === days.length - 1) || undefined}
              onPointerEnter={() => { if (start) setCalendar({ ...current, preview: unavailable ? undefined : day }); }}
              onClick={() => select(day)}>
              <span data-endpoint={selected || undefined}>{index + 1}
                {mark && <i aria-hidden data-tone={mark.tone} />}
              </span>
            </button>;
          })}
        </div>, cursor)}
      </div>
    </motion.div>;
  }

  const menu = calendar && renderCalendar(calendar);
  return <>
    <button type="button" ref={trigger} disabled={disabled} className={`ui-kit ui-field ui-date-trigger ${className}`}
      aria-label={label} aria-description={caption} aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined}
      onClick={() => open ? close(true) : show()} onKeyDown={escape}>
      <CalendarDays aria-hidden size={18} strokeWidth={1.6} />
      <span className="ui-date-label">{label}</span>
      <span className="ui-date-caption">
        <AnimatePresence initial={false}>
          <motion.span key={caption} initial={reduce ? false : { y: 6, opacity: 0 }} animate={{ y: 0, opacity: 1 }}
            exit={{ y: -6, opacity: 0 }} transition={{ duration: reduce ? 0 : 0.14 }}>{caption}</motion.span>
        </AnimatePresence>
      </span>
      <motion.span aria-hidden animate={{ rotate: open ? 180 : 0 }} transition={reduce ? { duration: 0 } : fastSpring}>
        <ChevronDown size={18} strokeWidth={1.6} />
      </motion.span>
    </button>
    {menu && (typeof HTMLElement.prototype.showPopover === "function" ? menu :
      createPortal(menu, trigger.current?.closest("dialog[open]") ?? document.body))}
  </>;
}
