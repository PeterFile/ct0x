import { t } from "../i18n/ui";
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Icon } from "../Icon";
import { Button } from "./Button";
import { Input } from "./Input";
import { Select } from "./Select";
import { Textarea } from "./Textarea";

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
    <Input type="search" ref={field} aria-label={label} placeholder={label} name="q" value={draft}
      onValueChange={setDraft}
      onCompositionStart={() => { composing.current = true; }}
      onCompositionEnd={() => { composing.current = false; }}
      onKeyDown={event => {
        if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        if (event.key === "Escape" && (draft || keyword)) {
          event.preventDefault();
          event.stopPropagation();
          submit("");
        }
      }}
      trailing={<>
        {(draft || keyword) && <Button variant="ghost" size="xs" className="size-7 px-0" aria-label={t("清除{0}搜索", scope)}
          onClick={() => submit("")}><Icon name="close" size={14} /></Button>}
        <Button type="submit" variant="ghost" size="xs" className="size-7 px-0" aria-label={action}><Icon name="search" size={16} /></Button>
      </>} />
  </form>;
}

export function Field({ label, name, initial, required, multiline, disabled }: {
  label: string; name: string; initial?: string; required?: boolean; multiline?: boolean; disabled?: boolean;
}) {
  const props = { label, name, defaultValue: initial, required, disabled };
  return multiline ? <Textarea {...props} /> : <Input {...props} />;
}

export function SelectField({ label, name, options, initial, placeholder, required, selected, onChange }: {
  label: string;
  name: string;
  options: ReadonlyArray<readonly [id: string, title: string]>;
  initial?: string;
  placeholder?: string;
  required?: boolean;
  selected?: string;
  onChange?: (value: string) => void;
}) {
  return <label>{label}<Select name={name} required={required} value={selected}
    defaultValue={selected === undefined ? initial ?? (placeholder ? "" : undefined) : undefined}
    onChange={onChange && (event => onChange(event.currentTarget.value))}>
    {placeholder && <option value="">{placeholder}</option>}
    {options.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
  </Select></label>;
}

export function Check({ name, label, initial, required, disabled, checked, onChange }: {
  name: string; label: string; initial?: boolean; required?: boolean;
  disabled?: boolean; checked?: boolean; onChange?: (checked: boolean) => void;
}) {
  return <label className="ops-check"><input type="checkbox" name={name} defaultChecked={initial} required={required}
    disabled={disabled} checked={checked} onChange={onChange && (event => onChange(event.currentTarget.checked))} />{label}</label>;
}
