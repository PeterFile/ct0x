import { useState, type ComponentProps, type ReactNode } from "react";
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

export type DisclosureProps = Omit<ComponentProps<"details">, "open"> & {
  label: ReactNode;
  summaryProps?: Omit<ComponentProps<"summary">, "children" | "onClick">;
  variant?: "default" | "plain";
  chevron?: boolean;
} & ({ open: boolean; onOpenChange: (open: boolean) => void } | { open?: boolean; onOpenChange?: never });

export function Disclosure({
  label, summaryProps, variant, chevron = true, className = "", open, onOpenChange, onToggle, children, ...props
}: DisclosureProps) {
  const reduce = useReduce();
  const [nativeOpen, setNativeOpen] = useState(!!open);
  return <details {...props} className={`${variant === "plain" ? "" : "ui-kit "}ui-accordion ${className}`}
    open={open} data-reduce={reduce || undefined} onToggle={event => {
      if (event.target !== event.currentTarget) return;
      if (!onOpenChange) setNativeOpen(event.currentTarget.open);
      onToggle?.(event);
    }}>
    <summary {...summaryProps} onClick={onOpenChange && (event => {
      event.preventDefault();
      onOpenChange(!open);
    })}>
      {label}
      {chevron && <ChevronDown className="ui-accordion-chevron" size={20} strokeWidth={1.5} aria-hidden />}
    </summary>
    <div className="ui-accordion-content" inert={onOpenChange ? !open : !nativeOpen}><div>{children}</div></div>
  </details>;
}

export function Accordion({ items, className, value, defaultValue = null, onValueChange }: AccordionProps) {
  const [selected, setSelected] = useState(defaultValue);
  const active = value === undefined ? selected : value;
  return items.map(({ id, label, description, content }) =>
    <Disclosure key={id} className={className} label={label} summaryProps={{ "aria-description": description }}
      open={active === id} onOpenChange={open => {
        const next = open ? id : null;
        if (value === undefined) setSelected(next);
        onValueChange?.(next);
      }}>
      {content}
    </Disclosure>);
}
