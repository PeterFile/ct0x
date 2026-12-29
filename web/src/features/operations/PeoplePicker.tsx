import { t } from "../../i18n/tasks";
import { useId, useLayoutEffect, useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import type { Member } from "../../api/types";

export type Person = Pick<Member, "id" | "name" | "role" | "provider_id" | "model">;
export type Choice = readonly [id: string, title: string];

type Props = {
  label: string;
  name: string;
  options: readonly Choice[];
  people: readonly Person[];
  selected?: string;
  initial?: string;
  required?: boolean;
  placeholder?: string;
  autoFocus?: boolean;
  groupModels?: boolean;
  emptyLabel?: string;
  onChange?: (id: string) => void;
};

export function personChoices({ people, options, groupModels }: Pick<Props, "people" | "options" | "groupModels">) {
  const profiles = new Map(people.map(person => [person.id, person]));
  const counts = new Map<string, number>();
  const suffixes = new Set<string>();
  const repeated = new Set<string>();
  for (const [id, title] of options) {
    counts.set(title, (counts.get(title) ?? 0) + 1);
    const suffix = id.slice(-8);
    if (suffixes.has(suffix)) repeated.add(suffix);
    suffixes.add(suffix);
  }
  return options.map(([id, title]) => {
    const person = profiles.get(id);
    const model = person?.model;
    const vendor = model?.includes("/") ? model.split("/")[0] : undefined;
    const group = groupModels && person ? [person.provider_id, vendor].filter(Boolean).join(" ") : "";
    const detail = [person?.role, groupModels && model].filter(Boolean).join(" ");
    const duplicate = (counts.get(title) ?? 0) > 1;
    const suffix = id.slice(-8);
    const identity = duplicate || !title ? repeated.has(suffix) ? id : suffix : undefined;
    const display = title || t("未命名成员");
    const text = [display, groupModels && model, duplicate && person?.role, identity].filter(Boolean).join(" ");
    return { id, text, detail, title: display, group, identity, available: !!person };
  });
}

function positionPanel(picker: HTMLElement, panel: HTMLElement) {
  let top = 0;
  let bottom = window.innerHeight;
  for (let parent = picker.parentElement; parent; parent = parent.parentElement) {
    if (getComputedStyle(parent).overflowY === "visible") continue;
    const box = parent.getBoundingClientRect();
    top = Math.max(top, box.top + parent.clientTop);
    bottom = Math.min(bottom, box.top + parent.clientTop + parent.clientHeight);
  }
  const field = picker.getBoundingClientRect();
  const submit = picker.closest("form")?.querySelector<HTMLButtonElement>("button[type=submit]")?.getBoundingClientRect();
  if (submit?.height && submit.top >= field.bottom) bottom = Math.min(bottom, submit.top);
  const above = field.top - top - 8;
  const below = bottom - field.bottom - 8;
  panel.dataset.side = above > below ? "above" : "below";
  panel.style.maxHeight = Math.max(120, Math.floor(Math.max(above, below))) + "px";
}

export function PeoplePicker(props: Props) {
  const { name, label, selected, initial, placeholder, required, autoFocus, onChange } = props;
  const [choice, setChoice] = useState(initial ?? "");
  const value = selected ?? choice;
  const [query, setQuery] = useState<string>();
  const [highlight, setHighlight] = useState("");
  const composing = useRef(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const native = useRef<HTMLSelectElement>(null);
  const picker = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const active = useRef<HTMLDivElement>(null);
  const list = useId();
  const field = useId();
  const open = query !== undefined;
  const items = personChoices(props);
  const groups = new Map<string, typeof items>();
  for (const item of items) {
    if (!groups.has(item.group)) groups.set(item.group, []);
    groups.get(item.group)!.push(item);
  }
  function results(text: string) {
    const term = text.trim().toLowerCase();
    return items.filter(item => item.available && (!term ||
      [item.text, item.detail, item.group].some(value => value.toLowerCase().includes(term))));
  }
  const matches = open ? results(query) : [];
  const index = matches.findIndex(item => item.id === highlight);
  const current = matches[index];
  useLayoutEffect(() => {
    const root = picker.current;
    const content = panel.current;
    if (!open || !root || !content) return;
    root.scrollIntoView?.({ block: "nearest" });
    const place = () => positionPanel(root, content);
    const scroll = (event: Event) => {
      if (event.target instanceof Node && event.target.contains(root)) place();
    };
    place();
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(place);
    observer?.observe(root);
    window.addEventListener("resize", place);
    document.addEventListener("scroll", scroll, true);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", place);
      document.removeEventListener("scroll", scroll, true);
    };
  }, [open]);
  useLayoutEffect(() => {
    if (!open) return;
    active.current?.scrollIntoView?.({ block: "nearest" });
  }, [open, current?.id, query]);

  function close() {
    composing.current = false;
    setQuery(undefined);
  }

  function choose(id: string) {
    setChoice(id);
    onChange?.(id);
    close();
    native.current?.focus();
  }

  function option(item: typeof items[number]) {
    return <option key={item.id} value={item.id} disabled={!item.available}>{item.text}</option>;
  }

  return <div className="people-picker" ref={picker} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget)) close();
  }}>
    <div className="ws-field">
      <span><label htmlFor={field}>{label}</label>{required && <span className="ws-required" aria-hidden="true">*</span>}</span>
      <Select id={field} ref={native} name={name} value={value} autoFocus={autoFocus} required={required} onFocus={close}
        onChange={event => choose(event.currentTarget.value)}>
        {placeholder && <option value="">{placeholder}</option>}
        {value && !items.some(item => item.id === value) && <option disabled value={value}>{t("原选择不可用")}</option>}
        {Array.from(groups, ([group, entries]) => group ?
          <optgroup key={group} label={group}>{entries.map(option)}</optgroup> : entries.map(option))}
      </Select>
    </div>
    <Button type="button" variant="icon" className="picker-search" ref={trigger} aria-expanded={open} aria-label={t("搜索{0}", label)}
      data-tip={t("搜索")} data-tip-side="above" aria-description={t("按名称或角色搜索")}
      onMouseDown={event => event.preventDefault()}
      onClick={() => {
        if (open) return close();
        setHighlight(value || results("")[0]?.id || "");
        setQuery("");
      }}><Icon name="search" size={15} /></Button>
    {open && <div className="picker-panel" ref={panel}>
      <div className="picker-current">{label} {items.find(item => item.id === value)?.text ?? (value ? t("原选择不可用") : placeholder ?? t("未选择"))}</div>
      <Input role="combobox" aria-label={t("搜索{0}", label)} autoFocus autoComplete="off" placeholder={t("输入名称或角色")}
        aria-controls={list} aria-expanded="true" aria-autocomplete="list" aria-activedescendant={current && list + "-" + index}
        value={query} onValueChange={text => {
          setHighlight(results(text)[0]?.id ?? "");
          setQuery(text);
        }}
        onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (!["Escape", "Enter", "ArrowUp", "ArrowDown"].includes(event.key)) return;
          event.preventDefault();
          event.stopPropagation();
          if (event.key === "Escape") {
            close();
            trigger.current?.focus();
          } else if (event.key === "Enter") {
            if (current) choose(current.id);
          } else if (matches.length) {
            const next = event.key === "ArrowUp" ? (index <= 0 ? matches.length - 1 : index - 1) : (index + 1) % matches.length;
            setHighlight(matches[next].id);
          }
        }} />
      <div role="listbox" aria-label={label} id={list}>
        {matches.map((item, i) => <div role="option" key={item.id} id={list + "-" + i} aria-selected={item.id === value}
          ref={index === i ? active : undefined} data-highlight={index === i}
          onMouseMove={() => setHighlight(item.id)}
          onMouseDown={event => event.preventDefault()} onClick={() => choose(item.id)}>
          <Avatar id={item.id} size={28} />
          <span>{item.title}<small>{item.detail || t("未填写角色")}</small>{item.identity && <small>{item.identity}</small>}</span>
          {item.id === value && <Icon name="check" size={16} />}
        </div>)}
      </div>
      {!matches.length ? <EmptyState size="sm" variant="no-results" align="start" headingAs="h4"
        title={!items.length && props.emptyLabel || t("没有符合条件的候选。")} /> :
        highlight && !current && <p role="status">{t("原候选已不可用，请重新选择。")}</p>}
    </div>}
  </div>;
}
