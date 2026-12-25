import { useEffect, useRef, useState } from "react";

function prefersReducedMotion() {
  return typeof window !== "undefined" && Boolean(window.matchMedia?.("(prefers-reduced-motion: reduce)").matches);
}

export function useAnimatedCount(target: number, animate: boolean, durationMs = 280): number {
  const safeTarget = Number.isFinite(target) ? Math.max(0, Math.round(target)) : 0;
  const immediate = !animate || prefersReducedMotion() || typeof requestAnimationFrame === "undefined";
  const [display, setDisplay] = useState(safeTarget);
  const currentRef = useRef(safeTarget);
  const rafRef = useRef(0);

  useEffect(() => {
    cancelAnimationFrame(rafRef.current);
    const from = currentRef.current;
    if (immediate || from === safeTarget) {
      currentRef.current = safeTarget;
      setDisplay(safeTarget);
      return;
    }

    const start = performance.now();
    const step = (now: number) => {
      const progress = Math.min(1, (now - start) / durationMs);
      const eased = 1 - (1 - progress) ** 3;
      const next = progress >= 1 ? safeTarget : Math.round(from + (safeTarget - from) * eased);
      currentRef.current = next;
      setDisplay(next);
      if (progress < 1) {
        rafRef.current = requestAnimationFrame(step);
      }
    };
    rafRef.current = requestAnimationFrame(step);
    return () => cancelAnimationFrame(rafRef.current);
  }, [safeTarget, immediate, durationMs]);

  if (immediate) {
    currentRef.current = safeTarget;
    return safeTarget;
  }
  return display;
}
