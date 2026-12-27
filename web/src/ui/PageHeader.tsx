import type { ReactNode } from "react";

export interface PageHeaderProps {
  title: ReactNode;
  breadcrumb?: ReactNode;
  badge?: ReactNode;
  metadata?: ReactNode;
  actions?: ReactNode;
  tabs?: ReactNode;
  children?: ReactNode;
  className?: string;
  rowClassName?: string;
}

export function PageHeader({
  title, breadcrumb, badge, metadata, actions, tabs, children, className = "",
  rowClassName = "flex min-w-0 flex-wrap items-start justify-between gap-3",
}: PageHeaderProps) {
  const heading = typeof title === "string" ? <h1 className="text-2xl leading-7 font-bold tracking-normal text-fg">{title}</h1> : title;
  const inset = breadcrumb || tabs ? "px-2.5 pt-2" : "";
  return (
    <header className={`ui-kit min-w-0 ${inset} ${className}`}>
      {breadcrumb && <div className="-mx-1.5 -mt-1 mb-2.5">{breadcrumb}</div>}
      <div className={rowClassName}>
        {badge || badge === 0 || metadata || metadata === 0 ? (
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2.5">{heading}{badge}</div>
            {(metadata || metadata === 0) && <div className="mt-2 flex flex-col gap-1 text-sm leading-5 text-fg-muted">{metadata}</div>}
          </div>
        ) : heading}
        {actions}
      </div>
      {tabs && <div className="mt-6 min-w-0">{tabs}</div>}
      {children}
    </header>
  );
}
