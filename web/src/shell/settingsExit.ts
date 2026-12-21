import { createContext, useContext, useLayoutEffect, type RefObject } from "react";

type Exit = (leave: () => void) => void;
export const SettingsExit = createContext<RefObject<Exit | null> | null>(null);

export function useSettingsExit(exit: Exit) {
  const guard = useContext(SettingsExit);
  useLayoutEffect(() => {
    if (!guard) return;
    guard.current = exit;
    return () => { guard.current = null; };
  }, [guard, exit]);
}
