import { useId, useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../Icon";
import "./choice-select.css";

type Choice = { value: string; label: string; detail?: string; folded?: boolean; badge?: boolean };

export function ChoiceSelect({ label, name, value, options, onChange, placeholder, disabled, searchable, foldedLabel }: {
  label: string; name?: string; value: string; options: readonly Choice[]; onChange: (value: string) => void;
  placeholder?: string; disabled?: boolean; searchable?: boolean; foldedLabel?: string;
}) {
  const id = useId();
  const field = useRef<HTMLDivElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const active = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState<string>();
  const [highlight, setHighlight] = useState<string | null>();
  const [expanded, setExpanded] = useState(false);
  const [flip, setFlip] = useState(false);
  const open = !disabled && query !== undefined;
  const selected = options.find(item => item.value === value);
  const term = query?.trim().toLowerCase();
  const folded = foldedLabel && !term ? options.filter(item => item.folded) : [];
  const matches: readonly (Choice | { value: null; label: string; detail: string })[] = term
    ? options.filter(item => item.value && [item.label, item.value, item.detail].some(text => text?.toLowerCase().includes(term)))
    : foldedLabel && folded.length ? [
        ...options.filter(item => !item.folded),
        { value: null, label: foldedLabel, detail: String(folded.length) },
        ...(expanded ? folded : []),
      ] : options;
  const index = Math.max(0, matches.findIndex(item => term && highlight === undefined
    ? item.value?.toLowerCase() === term || item.label.toLowerCase() === term
    : item.value === highlight));
  const current = matches[index];

  useLayoutEffect(() => {
    if (!open || !field.current || !menu.current) {
      setFlip(false);
      return;
    }
    const fieldRect = field.current.getBoundingClientRect();
    const menuHeight = menu.current.offsetHeight || menu.current.getBoundingClientRect().height;
    const spaceBelow = window.innerHeight - 12 - fieldRect.bottom - 5;
    const spaceAbove = fieldRect.top - 12 - 5;
    setFlip(menuHeight > spaceBelow && spaceAbove > spaceBelow);
    menu.current.scrollIntoView?.({ block: "nearest" });
  }, [open, matches.length]);
  useLayoutEffect(() => {
    if (open) active.current?.scrollIntoView?.({ block: "nearest" });
  }, [open, current?.value]);

  function show() {
    setExpanded(!!selected?.folded);
    setHighlight(value);
    setQuery("");
  }
  function choose(item: typeof matches[number]) {
    if (item.value === null) {
      setHighlight(null);
      setExpanded(!expanded);
      return;
    }
    setQuery(undefined);
    onChange(item.value);
  }

  return <div className="choice-select" data-disabled={disabled ? "true" : undefined} data-open={open ? "true" : undefined}>
    <label htmlFor={id}>{label}</label>
    {name && <input type="hidden" name={name} value={value} disabled={disabled} />}
    <div className="choice-field" ref={field}>
      <input id={id} role="combobox" autoComplete="off" disabled={disabled} readOnly={!searchable}
        aria-autocomplete={searchable ? "list" : "none"} aria-expanded={open}
        aria-controls={open ? id + "-list" : undefined}
        aria-activedescendant={open && current ? id + "-" + index : undefined}
        placeholder={open && searchable ? (selected?.label ? `搜索 ${label}（当前：${selected.label}）` : `搜索 ${label}`) : placeholder}
        value={open && searchable ? query : selected?.label ?? value}
        onBlur={() => setQuery(undefined)} onClick={() => {
          if (!searchable) {
            if (open) setQuery(undefined);
            else show();
          } else if (open && !query) {
            setQuery(undefined);
          } else if (!open) {
            show();
          }
        }}
        onChange={event => { setHighlight(undefined); setQuery(event.currentTarget.value); }}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          const key = event.key;
          if (!open && searchable && key.length === 1 && !event.ctrlKey && !event.metaKey) event.currentTarget.select();
          if (key === "Escape" && !open) return;
          if (!["Escape", "Enter", "ArrowUp", "ArrowDown"].includes(key) && (searchable || key !== " ")) return;
          event.preventDefault();
          event.stopPropagation();
          if (key === "Escape") setQuery(undefined);
          else if (!open) show();
          else if (key === "Enter" || key === " ") {
            if (current) choose(current);
          } else if (matches.length) {
            const next = (index + (key === "ArrowUp" ? -1 : 1) + matches.length) % matches.length;
            setHighlight(matches[next].value);
          }
        }} />
      <Icon name="down" size={16} />
      {open && <div className="choice-menu" id={id + "-list"} role="listbox" aria-label={label} ref={menu}
        data-flip={flip ? "true" : undefined}
        onMouseDown={event => event.preventDefault()}>
        {matches.map((item, i) => <div key={item.value === null ? "fold" : "option-" + item.value} role="option" id={id + "-" + i}
          aria-label={item.detail ? item.label + " " + item.detail : item.label}
          aria-expanded={item.value === null ? expanded : undefined}
          aria-selected={item.value === value} data-badge={item.value !== null && item.badge || undefined} data-highlight={index === i} ref={index === i ? active : undefined}
          onMouseEnter={() => setHighlight(item.value)}
          onClick={() => choose(item)}>
          <span>{item.label}</span>
          {item.detail && <small>{item.detail}</small>}
          {item.value === null ? <Icon name="down" size={16} /> : item.value === value && <Icon name="check" size={16} />}
        </div>)}
        {!matches.length && <p role="status">{term ? "没有匹配项" : "暂无可选项"}</p>}
      </div>}
    </div>
  </div>;
}
