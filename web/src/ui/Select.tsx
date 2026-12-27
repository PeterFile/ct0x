import { createElement, type ComponentProps, type ReactNode } from "react";
import { useReduce } from "./useReduce";
import "./select.css";

export type SelectOption = {
  value: string;
  label: string;
  description?: string;
  icon?: ReactNode;
  disabled?: boolean;
};

export type SelectGroup = {
  label: string;
  disabled?: boolean;
  options: readonly SelectOption[];
};

export type SelectProps = ComponentProps<"select"> & {
  options?: readonly (SelectOption | SelectGroup)[];
};

export function Select({ options, children, className = "", onPointerDown, onKeyDown, ...props }: SelectProps) {
  const reduce = useReduce();
  const custom = !props.multiple && props.size === undefined && typeof window !== "undefined" &&
    "HTMLSelectedContentElement" in window && CSS.supports("appearance: base-select");

  function option({ value, label, icon, description, disabled }: SelectOption) {
    return <option key={value} value={value} disabled={disabled} aria-description={description}>
      {custom && icon && <span className="ui-select-icon" aria-hidden>{icon}</span>}
      {custom ? <span className="ui-select-label" data-description={description}>{label}</span> : label}
    </option>;
  }

  return <select {...props} className={`ui-kit ui-field ui-select ${className}`} data-reduce={reduce || undefined}
    onPointerDown={event => {
      onPointerDown?.(event);
      const select = event.currentTarget;
      if (custom && !event.defaultPrevented && event.button === 0 && !select.querySelector("option:enabled")) {
        select.focus({ preventScroll: true });
      }
    }}
    onKeyDown={event => {
      if (event.key === "Escape" && (event.target instanceof HTMLOptionElement ||
        (custom && event.currentTarget.matches(":open")))) event.stopPropagation();
      onKeyDown?.(event);
    }}>
    {custom && <button type="button" aria-hidden>{createElement("selectedcontent")}</button>}
    {options?.map(item => "options" in item ?
      <optgroup key={item.label} label={item.label} disabled={item.disabled}>{item.options.map(option)}</optgroup> :
      option(item))}
    {children}
  </select>;
}
