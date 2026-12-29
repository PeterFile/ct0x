import { useEffectEvent, useLayoutEffect, useRef, type RefObject } from "react";
import { useReduce } from "./useReduce";

const dampingRatio = 0.68;
const phase = Math.acos(dampingRatio);
const searchScale = Array.from({ length: 25 }, (_, index) => {
  const angle = (2 * Math.PI - phase) * index / 24;
  const decay = Math.exp(-angle * dampingRatio / Math.sin(phase));
  return `scale(${1 - 0.06 * decay * Math.sin(angle + phase) / Math.sin(phase)})`;
});

export function usePanelEntrance(panel: RefObject<HTMLElement | null>, open: boolean, side: "top" | "bottom" | "center") {
  const reduce = useReduce();
  const playing = useRef<Animation[]>([]);
  const enter = useEffectEvent(() => {
    const node = panel.current;
    if (reduce || !node?.animate) return;
    if (side === "center") {
      playing.current = [node.animate({ transform: searchScale }, { duration: 180 })];
      return;
    }
    const from = `translateY(${side === "top" ? 6 : -6}px) scale(0.96, 0.86)`;
    playing.current = [
      node.animate({ transform: [from, "none"] }, { duration: 360, easing: "cubic-bezier(.2, 1.45, .35, 1)" }),
      node.animate({ opacity: [0, 1] }, { duration: 170, easing: "ease-out" }),
    ];
  });

  function stop() {
    for (const animation of playing.current) animation.cancel();
    playing.current = [];
  }

  useLayoutEffect(() => {
    if (open) enter();
    return stop;
  }, [open]);
  useLayoutEffect(() => {
    if (reduce) stop();
  }, [reduce]);
  return reduce;
}
