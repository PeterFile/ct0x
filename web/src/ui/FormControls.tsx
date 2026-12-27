import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Icon } from "../Icon";
import { Button } from "./Button";
import { Select as UiSelect } from "./Select";

export type SelectOption = readonly [id: string, title: string];

export const value = (data: FormData, name: string) => String(data.get(name) ?? "").trim();
export const optional = (data: FormData, name: string) => value(data, name) || undefined;

export function Submit({ label, busy, tone, primary, className }: {
  label: string; busy: boolean; tone?: "danger" | "danger-solid"; primary?: boolean; className?: string;
}) {
  const variant = tone ? "destructive" : primary ? "primary" : "secondary";
  return <Button type="submit" variant={variant} className={className} disabled={busy}>{label}</Button>;
}

export function Form({ onSubmit, children, readOnly }: { onSubmit: (data: FormData) => unknown; children: ReactNode; readOnly?: boolean }) {
  function handle(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (readOnly) return;
    void onSubmit(new FormData(event.currentTarget));
  }
  return <form onSubmit={handle}>{readOnly === undefined ? children :
    <fieldset className="ops-fields" disabled={readOnly}>{children}</fieldset>}</form>;
}

export function Search({ scope, label, action, keyword, onSearch, showScope = true }: {
  scope: string; label: string; action: string; keyword: string; onSearch: (keyword: string) => void; showScope?: boolean;
}) {
  const field = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [draft, setDraft] = useState(keyword);
  useEffect(() => setDraft(keyword), [keyword]);

  function submit(next: string) {
    setDraft(next);
    onSearch(next);
    field.current?.focus({ preventScroll: true });
  }

  return <form className="ops-search" role="search" aria-label={scope} onSubmit={event => {
    event.preventDefault();
    if (!composing.current) submit(draft.trim());
  }}>
    {showScope && <span>{scope}</span>}
    <div>
      <input type="search" ref={field} aria-label={label} placeholder={label} name="q" value={draft}
        onChange={event => setDraft(event.currentTarget.value)}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (event.key === "Escape" && (draft || keyword)) {
            event.preventDefault();
            event.stopPropagation();
            submit("");
          }
        }} />
      {(draft || keyword) && <button type="button" className="icon-button" aria-label={`清除${scope}搜索`}
        onClick={() => submit("")}><Icon name="close" size={14} /></button>}
      <button type="submit" className="icon-button" aria-label={action}><Icon name="search" size={16} /></button>
    </div>
  </form>;
}

export function Field({ label, name, initial, required, multiline, disabled }: {
  label: string; name: string; initial?: string; required?: boolean; multiline?: boolean; disabled?: boolean;
}) {
  return <label>{label}{multiline ?
    <textarea name={name} defaultValue={initial} required={required} disabled={disabled} /> :
    <input name={name} defaultValue={initial} required={required} disabled={disabled} />
  }</label>;
}

export function Select({ label, name, options, initial, placeholder, required, selected, onChange }: {
  label: string;
  name: string;
  options: readonly SelectOption[];
  initial?: string;
  placeholder?: string;
  required?: boolean;
  selected?: string;
  onChange?: (value: string) => void;
}) {
  return <label>{label}<UiSelect name={name} required={required} value={selected}
    defaultValue={selected === undefined ? initial ?? (placeholder ? "" : undefined) : undefined}
    onChange={onChange && (event => onChange(event.currentTarget.value))}>
    {placeholder && <option value="">{placeholder}</option>}
    {options.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
  </UiSelect></label>;
}

export function Check({ name, label, initial, required }: {
  name: string; label: string; initial?: boolean; required?: boolean;
}) {
  return <label className="ops-check"><input type="checkbox" name={name} defaultChecked={initial} required={required} />{label}</label>;
}
