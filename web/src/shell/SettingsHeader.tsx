import { createContext, useContext, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { PageHeader } from "../ui/PageHeader";

export const SettingsActions = createContext<HTMLElement | null | undefined>(undefined);

export function SettingsHeader({ title, actions }: { title: string; actions?: ReactNode }) {
  const slot = useContext(SettingsActions);
  if (slot === undefined) return <PageHeader title={title} actions={actions} />;
  return <>
    <h1 className="sr-only">{title}</h1>
    {slot && actions && createPortal(actions, slot)}
  </>;
}
