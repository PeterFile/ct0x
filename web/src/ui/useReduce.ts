import { useContext, useSyncExternalStore } from "react";
import { MotionConfigContext } from "motion/react";

export const spring = { type: "spring", stiffness: 420, damping: 34 } as const;
export const fastSpring = { ...spring, stiffness: 520 } as const;

const preference = typeof window === "undefined" ? undefined : window.matchMedia?.("(prefers-reduced-motion: reduce)");

function subscribe(notify: () => void) {
  preference?.addEventListener?.("change", notify);
  return () => preference?.removeEventListener?.("change", notify);
}

export function useReduce() {
  const { reducedMotion } = useContext(MotionConfigContext);
  const prefers = useSyncExternalStore(subscribe, () => !!preference?.matches, () => false);
  return prefers || reducedMotion === "always";
}
