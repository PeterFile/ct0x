import { useState, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { useReduce } from "./useReduce";
import "./accordion.css";

export type AccordionItem = {
  id: string;
  label: ReactNode;
  description?: string;
  content: ReactNode;
};

export type AccordionProps = {
  items: readonly AccordionItem[];
  className?: string;
  value?: string | null;
  defaultValue?: string | null;
  onValueChange?: (value: string | null) => void;
};

export function Accordion({ items, className = "", value, defaultValue = null, onValueChange }: AccordionProps) {
  const [selected, setSelected] = useState(defaultValue);
  const active = value === undefined ? selected : value;
  const reduce = useReduce();

  return items.map(({ id, label, description, content }) => {
    const open = active === id;
    return <details key={id} className={`ui-kit ui-accordion ${className}`} open={open} data-reduce={reduce || undefined}>
      <summary aria-description={description} onClick={event => {
        event.preventDefault();
        const next = open ? null : id;
        if (value === undefined) setSelected(next);
        onValueChange?.(next);
      }}>
        {label}
        <ChevronDown size={20} strokeWidth={1.5} aria-hidden />
      </summary>
      <div className="ui-accordion-content" inert={!open}><div>{content}</div></div>
    </details>;
  });
}
