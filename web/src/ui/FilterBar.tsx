import { t } from "../i18n/ui";
import { useCallback, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown, Plus, Search, X } from "lucide-react";
import { AnimatePresence, motion, useIsPresent, useSpring, useTransform } from "motion/react";
import { Button } from "./Button";
import { Input } from "./Input";
import { fastSpring, spring, useReduce } from "./useReduce";
import "./filter-bar.css";

export type FilterOption = { value: string; label: string; count?: number };

export type FilterDefinition<Key extends string = string> = {
  id: Key;
  label: string;
  icon?: ReactNode;
  options: readonly FilterOption[];
  single?: boolean;
  optional?: boolean;
  placeholder?: string;
};

export type FilterValue<Key extends string = string> = {
  search: string;
  filters: Partial<Record<Key, readonly string[]>>;
};

const defaultLabels = () => ({
  add: t("筛选"),
  addTitle: t("添加筛选"),
  reset: t("全部重置"),
  separator: t("、"),
  clear: t("清空"),
  apply: t("应用"),
  selected: (count: number) => t("已选 {0} 项", count),
  results: (matched: number, total: number) => t("匹配 {0} 项，共 {1} 项", matched, total),
});

type Labels = ReturnType<typeof defaultLabels>;

export type FilterBarProps<Key extends string = string> = {
  definitions: readonly FilterDefinition<Key>[];
  value: FilterValue<Key>;
  onChange: (value: FilterValue<Key>) => void;
  label?: string;
  searchLabel?: string;
  placeholder?: string;
  searchRef?: RefObject<HTMLInputElement | null>;
  results?: { matched: number; total: number };
  disabled?: boolean;
  labels?: Partial<Labels>;
};

function ResultCount({ matched, total, format }: { matched: number; total: number; format: Labels["results"] }) {
  const reduce = useReduce();
  const count = useSpring(matched, spring);
  const text = useTransform(count, value => format(Math.max(0, Math.min(total, Math.round(value))), total));
  useLayoutEffect(() => {
    if (reduce) count.jump(matched);
    else count.set(matched);
  }, [count, reduce, matched]);
  return <span role="status" aria-label={format(matched, total)}><motion.span aria-hidden>{text}</motion.span></span>;
}

function FilterPanel({ anchor, id, label, onDismiss, children }: {
  anchor: HTMLButtonElement;
  id: string;
  label: string;
  onDismiss: () => void;
  children: ReactNode;
}) {
  const panel = useRef<HTMLDivElement>(null);
  const present = useIsPresent();
  const reduce = useReduce();

  useLayoutEffect(() => {
    const node = panel.current;
    if (!node || !present) return;
    const position = () => {
      const rect = anchor.getBoundingClientRect();
      const box = node.getBoundingClientRect();
      const scale = box.width / node.offsetWidth || 1;
      const below = rect.bottom + 8 * scale;
      const above = rect.top - box.height - 8 * scale;
      const top = below + box.height + 8 <= window.innerHeight || above < 8 ? below : above;
      node.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - box.width - 8)) / scale + "px";
      node.style.top = Math.max(8, Math.min(top, window.innerHeight - box.height - 8)) / scale + "px";
    };
    const outside = (event: Event) => {
      if (event.target instanceof Node && !node.contains(event.target) && !anchor.contains(event.target)) onDismiss();
    };
    const onScroll = (event: Event) => {
      if (event.target instanceof Element && !event.target.contains(anchor)) return;
      position();
    };
    position();
    node.querySelector<HTMLElement>("input, button")?.focus({ preventScroll: true });
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(position);
    observer?.observe(node);
    observer?.observe(anchor);
    window.addEventListener("resize", position);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("pointerdown", outside, true);
    window.addEventListener("focusin", outside, true);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("pointerdown", outside, true);
      window.removeEventListener("focusin", outside, true);
    };
  }, [anchor, present, onDismiss]);

  function navigate(event: KeyboardEvent<HTMLDivElement>) {
    if (event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    const { key, currentTarget, target } = event;
    if (key === "Escape" || key === "Tab") {
      if (key === "Tab") {
        const controls = currentTarget.querySelectorAll("input, button:enabled");
        if (target !== controls[event.shiftKey ? 0 : controls.length - 1]) return;
      } else event.preventDefault();
      event.stopPropagation();
      onDismiss();
      anchor.focus({ preventScroll: true });
      return;
    }
    const input = target instanceof HTMLInputElement;
    if (input && key === "Enter") {
      event.preventDefault();
      return;
    }
    if (key !== "ArrowDown" && key !== "ArrowUp" && (input || (key !== "Home" && key !== "End"))) return;
    const items = [...currentTarget.querySelectorAll<HTMLButtonElement>(".filter-option")];
    if (!items.length) return;
    event.preventDefault();
    const index = items.findIndex(item => item === target);
    const next = key === "Home" ? 0 : key === "End" ? items.length - 1 :
      key === "ArrowDown" ? (index + 1) % items.length : index <= 0 ? items.length - 1 : index - 1;
    items[next].focus();
    if (index >= 0 && items[next].role === "radio") items[next].click();
  }

  return createPortal(
    <div ref={panel} className="ui-kit filter-panel" id={id} role="dialog" aria-label={label}
      aria-hidden={!present} inert={!present} onKeyDown={navigate}>
      <motion.div className="filter-sheet" initial={reduce ? false : { opacity: 0, scale: 0.96, y: -2 }}
        animate={{ opacity: 1, scale: 1, y: 0 }}
        exit={{ opacity: 0, scale: reduce ? 1 : 0.97, y: reduce ? 0 : -3, transition: { duration: reduce ? 0 : 0.1 } }}
        transition={fastSpring}>
        {children}
      </motion.div>
    </div>,
    anchor.closest("dialog[open]") ?? document.body,
  );
}

function FilterChoices({ definition, selected, onApply, text }: {
  definition: FilterDefinition;
  selected: readonly string[];
  onApply: (selected: readonly string[]) => void;
  text: Labels;
}) {
  const input = useRef<HTMLInputElement>(null);
  const [draft, setDraft] = useState(selected);
  const [search, setSearch] = useState("");
  const needle = search.trim().toLocaleLowerCase();
  const options = definition.options.filter(option => option.label.toLocaleLowerCase().includes(needle));
  const tabStop = definition.single ? options.find(item => draft.includes(item.value)) ?? options[0] : undefined;
  return <>
    <Input ref={input} className="filter-search" leadingIcon={<Search size={16} aria-hidden />}
      type="search" aria-label={t("搜索{0}", definition.label)} placeholder={definition.placeholder ?? t("搜索{0}", definition.label) + "…"}
      value={search} onValueChange={setSearch} />
    <div className="filter-options" role={definition.single ? "radiogroup" : "group"} aria-label={definition.label}>
      {options.map(({ value, label, count }) => {
        const checked = draft.includes(value);
        return <button key={value} type="button" role={definition.single ? "radio" : "checkbox"}
          aria-checked={checked} aria-label={label} className="filter-option" tabIndex={tabStop && value !== tabStop.value ? -1 : undefined}
          onMouseDown={event => event.preventDefault()}
          onClick={() => setDraft(definition.single ? [value] : checked ? draft.filter(item => item !== value) : [...draft, value])}>
          <span className="filter-check">{checked && <Check size={14} strokeWidth={3} aria-hidden />}</span>
          <span>{label}</span>
          {count !== undefined && <span className="filter-count">{count}</span>}
        </button>;
      })}
      {!options.length && <span className="filter-empty">{t("没有匹配的选项")}</span>}
    </div>
    <div className="filter-actions">
      <span aria-live="polite">{text.selected(draft.length)}</span>
      <Button size="xs" variant="outline" disabled={!draft.length}
        onClick={() => { setDraft([]); input.current?.focus(); }}>{text.clear}</Button>
      <Button size="xs" onClick={() => onApply(draft)}>{text.apply}</Button>
    </div>
  </>;
}

export function FilterBar<Key extends string>({ definitions, value, onChange, results, label = t("筛选"), searchLabel = t("搜索"),
  placeholder = searchLabel, searchRef, disabled, labels: overrides }: FilterBarProps<Key>) {
  const text = { ...defaultLabels(), ...overrides };
  const input = useRef<HTMLInputElement>(null);
  const search = searchRef ?? input;
  const [composition, setComposition] = useState<string | null>(null);
  const [open, setOpen] = useState<{ anchor: HTMLButtonElement; id: Key | null; key: number } | null>(null);
  const sequence = useRef(0);
  const panelId = useId() + "-" + open?.key;
  const dismiss = useCallback(() => setOpen(null), []);
  const reduce = useReduce();
  const visible = definitions.filter(item => !item.optional || value.filters[item.id]?.length);
  const extra = definitions.filter(item => item.optional && !value.filters[item.id]?.length);
  const editing = definitions.find(item => item.id === open?.id);
  const adding = open?.id === null || !!editing?.optional && !value.filters[editing.id]?.length;
  const active = !!value.search || visible.some(item => value.filters[item.id]?.length);

  useLayoutEffect(() => {
    if (disabled || (open && !open.anchor.isConnected)) {
      dismiss();
      setComposition(null);
    }
  }, [disabled, open, dismiss, value]);

  function show(anchor: HTMLButtonElement, id: Key | null) {
    setOpen(open?.anchor === anchor && open.id === id ? null : { anchor, id, key: ++sequence.current });
  }

  function apply(definition: FilterDefinition<Key>, selected: readonly string[]) {
    const previous = value.filters[definition.id] ?? [];
    dismiss();
    if (definition.optional && (!previous.length || !selected.length)) search.current?.focus();
    else open?.anchor.focus();
    if (previous.length === selected.length && previous.every(item => selected.includes(item))) return;
    const filters = { ...value.filters };
    if (selected.length) filters[definition.id] = selected;
    else delete filters[definition.id];
    onChange({ ...value, filters });
  }

  function updateSearch(next: string) {
    if (next !== value.search) onChange({ ...value, search: next });
  }

  return <fieldset className="ui-kit filter-bar" aria-label={label} disabled={disabled} data-reduce={reduce}>
    <Input type="search" ref={search} className="filter-search" size="sm" leadingIcon={<Search className="filter-search-icon" size={20} aria-hidden />}
      aria-label={searchLabel} placeholder={placeholder} value={composition ?? value.search}
      onCompositionStart={event => setComposition(event.currentTarget.value)}
      onCompositionEnd={event => { setComposition(null); updateSearch(event.currentTarget.value); }}
      onValueChange={next => composition === null ? updateSearch(next) : setComposition(next)}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        if (event.key === "Enter") event.preventDefault();
        if (event.key === "Escape" && value.search) {
          event.preventDefault();
          event.stopPropagation();
          updateSearch("");
        }
      }}
      trailing={value.search && <button type="button" aria-label={t("清空搜索")} className="filter-dismiss"
        onClick={() => { updateSearch(""); search.current?.focus(); }}><X size={16} aria-hidden /></button>} />
    {visible.map(item => {
      const selected = value.filters[item.id] ?? [];
      const summary = selected.map(id => item.options.find(option => option.value === id)?.label ?? id).join(text.separator);
      const expanded = open?.id === item.id;
      return <div className="filter-chip" key={item.id} data-selected={!!selected.length}>
        <button type="button" aria-label={item.label} aria-description={summary || undefined} aria-expanded={expanded}
          aria-haspopup="dialog" aria-controls={expanded ? panelId : undefined} className="filter-trigger"
          onClick={event => show(event.currentTarget, item.id)}>
          {!selected.length && item.icon}{item.label}
          {selected.length ? <span title={summary}>{summary}</span> : <ChevronDown size={14} aria-hidden />}
        </button>
        {!!selected.length && <button type="button" className="filter-dismiss" aria-label={t("移除{0}筛选", item.label)}
          onClick={event => {
            const trigger = event.currentTarget.previousElementSibling;
            if (trigger instanceof HTMLButtonElement) trigger.focus();
            apply(item, []);
          }}><X size={16} aria-hidden /></button>}
      </div>;
    })}
    {!!extra.length && <button type="button" className="filter-add" aria-label={text.addTitle} aria-haspopup="dialog"
      aria-expanded={adding} aria-controls={adding ? panelId : undefined}
      onClick={event => adding ? dismiss() : show(event.currentTarget, null)}>
      <Plus size={16} aria-hidden />{text.add}
    </button>}
    {(results || active) && <div className="filter-summary">
      {results && <ResultCount {...results} format={text.results} />}
      {active && <button type="button" onClick={() => { dismiss(); onChange({ search: "", filters: {} }); search.current?.focus(); }}>
        {text.reset}
      </button>}
    </div>}
    <AnimatePresence>
      {open && !disabled && <FilterPanel key={open.key} anchor={open.anchor} id={panelId}
        label={editing?.label ?? text.addTitle} onDismiss={dismiss}>
        {editing ? <FilterChoices definition={editing} selected={value.filters[editing.id] ?? []} text={text}
          onApply={selected => apply(editing, selected)} /> :
          <div className="filter-options filter-extra">
            <span>{text.addTitle}</span>
            {extra.map(item => <button key={item.id} type="button" className="filter-option"
              onClick={() => show(open.anchor, item.id)}>{item.icon}{item.label}</button>)}
          </div>}
      </FilterPanel>}
    </AnimatePresence>
  </fieldset>;
}
