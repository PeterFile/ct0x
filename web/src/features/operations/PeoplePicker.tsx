import { useId, useLayoutEffect, useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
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
  onChange?: (id: string) => void;
};

function choices({ people, options, groupModels }: Props) {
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
    const group = groupModels && person ? [person.provider_id, vendor].filter(Boolean).join(" · ") : "";
    const detail = [person?.role, groupModels && model].filter(Boolean).join(" · ");
    const duplicate = (counts.get(title) ?? 0) > 1;
    const suffix = id.slice(-8);
    const identity = duplicate ? repeated.has(suffix) ? id : suffix : undefined;
    const text = [title, groupModels && model, duplicate && person?.role, identity].filter(Boolean).join(" · ");
    return { id, text, detail, title, group, identity, available: !!person };
  });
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
  const active = useRef<HTMLDivElement>(null);
  const list = useId();
  const open = query !== undefined;
  const items = choices(props);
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
    if (!open) return;
    active.current?.scrollIntoView?.({ block: "nearest" });
    picker.current?.scrollIntoView?.({ block: "nearest" });
  }, [open, current?.id, query]);

  function choose(id: string) {
    setChoice(id);
    onChange?.(id);
    setQuery(undefined);
    native.current?.focus();
  }

  function option(item: typeof items[number]) {
    return <option key={item.id} value={item.id} disabled={!item.available}>{item.text}</option>;
  }

  return <div className="people-picker" ref={picker} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget)) setQuery(undefined);
  }}>
    <label>{label}
      <select ref={native} name={name} value={value} autoFocus={autoFocus} required={required}
        onChange={event => choose(event.currentTarget.value)}>
        {placeholder && <option value="">{placeholder}</option>}
        {value && !items.some(item => item.id === value) && <option disabled value={value}>原选择不可用</option>}
        {Array.from(groups, ([group, entries]) => group ?
          <optgroup key={group} label={group}>{entries.map(option)}</optgroup> : entries.map(option))}
      </select>
    </label>
    <button type="button" className="picker-search" ref={trigger} aria-expanded={open} aria-label={`搜索${label}`}
      data-tip={`按名称或角色搜索${label}`} onClick={() => {
        setHighlight(value || results("")[0]?.id || "");
        setQuery(open ? undefined : "");
      }}><Icon name="search" size={15} /></button>
    {open && <div className="picker-panel">
      <input role="combobox" aria-label={`搜索${label}`} autoFocus autoComplete="off" placeholder="输入名称或角色"
        aria-controls={list} aria-expanded="true" aria-autocomplete="list" aria-activedescendant={current && list + "-" + index}
        value={query} onChange={event => {
          const text = event.currentTarget.value;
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
            setQuery(undefined);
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
          onMouseEnter={() => setHighlight(item.id)}
          onMouseDown={event => event.preventDefault()} onClick={() => choose(item.id)}>
          <Avatar id={item.id} size={28} />
          <span>{item.title}<small>{item.detail || "未填写角色"}</small>{item.identity && <small>{item.identity}</small>}</span>
          {item.id === value && <Icon name="check" size={16} />}
        </div>)}
      </div>
      {!matches.length ? <p role="status">没有符合条件的候选。</p> :
        highlight && !current && <p role="status">原候选已不可用，请重新选择。</p>}
    </div>}
  </div>;
}
