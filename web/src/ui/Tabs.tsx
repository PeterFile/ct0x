import { useId, useState, type KeyboardEvent, type ReactNode } from "react";

export function moveButtonFocus(event: KeyboardEvent<HTMLElement>) {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing) return;
  if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
  const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>(":scope > button:enabled"));
  const current = buttons.findIndex(button => button === event.target);
  if (current < 0) return;
  event.preventDefault();
  const offset = event.key === "ArrowRight" ? 1 : -1;
  const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 :
    (current + offset + buttons.length) % buttons.length;
  buttons[next].focus();
}

type TabsProps<T extends string> = {
  label: string;
  labels: Record<T, string>;
  counts?: Record<T, number>;
  value: T;
  onChange: (value: T) => void;
  className: string;
  panelClassName: string;
  feedback?: ReactNode;
  focusPanel?: boolean;
  children: ReactNode;
};

export function Tabs<T extends string>({ label, labels, counts, value, onChange, className, panelClassName, feedback, focusPanel, children }: TabsProps<T>) {
  const id = useId();
  const [focused, setFocused] = useState<T>();
  const keys = Object.keys(labels) as T[];
  return <>
    <div className={className} role="tablist" aria-label={label} onKeyDown={moveButtonFocus}
      onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget)) setFocused(undefined); }}>
      {keys.map(key => {
        const count = counts?.[key] ?? 0;
        return <button key={key} type="button" role="tab" id={id + key} aria-label={labels[key]}
          aria-controls={id + "panel-" + key} aria-selected={value === key} tabIndex={(focused ?? value) === key ? 0 : -1}
          aria-description={count > 0 ? `${count} 项` : undefined}
          onFocus={() => setFocused(key)} onClick={() => onChange(key)}>
          {labels[key]}{count > 0 && <span aria-hidden="true">{count}</span>}
        </button>;
      })}
    </div>
    {feedback}
    {keys.map(key => <div key={key} role="tabpanel" id={id + "panel-" + key} aria-labelledby={id + key}
      hidden={value !== key} className={value === key ? panelClassName : undefined} tabIndex={focusPanel ? 0 : undefined}>
      {value === key && children}
    </div>)}
  </>;
}
