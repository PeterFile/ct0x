import { useId, type ReactNode, type Ref } from "react";
import { motion } from "motion/react";
import { moveButtonFocus } from "./Tabs";
import { useReduce } from "./useReduce";
import "./segmented-control.css";

export type SegmentedControlProps<T extends string | number> = {
  label: string;
  items: readonly { value: T; label: ReactNode; icon?: ReactNode; disabled?: boolean }[];
  value: T | undefined;
  onChange: (value: T) => void;
  activeRef?: Ref<HTMLButtonElement>;
  compact?: boolean;
  className?: string;
};

export function SegmentedControl<T extends string | number>({
  label, items, value, onChange, activeRef, compact, className = "",
}: SegmentedControlProps<T>) {
  const id = useId();
  const reduce = useReduce();
  return <div className={`ui-kit ui-field ui-segments ${className}`} data-compact={compact || undefined}
    role="group" aria-label={label} onKeyDown={moveButtonFocus}>
    {items.map(item => <button key={item.value} type="button" disabled={item.disabled}
      ref={value === item.value ? activeRef : undefined} aria-pressed={value === item.value} onClick={() => onChange(item.value)}>
      {value === item.value && <motion.span className="ui-segment-mark" aria-hidden
        layoutId={reduce ? undefined : id} layoutDependency={value}
        transition={{ type: "spring", stiffness: 480, damping: 44 }} style={{ borderRadius: 999 }} />}
      {item.icon && <span className="ui-segment-icon" aria-hidden>{item.icon}</span>}
      <span className="ui-segment-label">{item.label}</span>
    </button>)}
  </div>;
}
