import { useCallback, useState } from "react";

export function useChannelSpace() {
  const [space, setSpace] = useState<"wide" | "narrow">("wide");
  const measure = useCallback((header: HTMLElement | null) => {
    if (!header || typeof ResizeObserver === "undefined") return;
    const update = (width: number) => {
      if (width > 0) setSpace(width < 500 ? "narrow" : "wide");
    };
    update(header.getBoundingClientRect().width);
    const observer = new ResizeObserver(() => update(header.getBoundingClientRect().width));
    observer.observe(header);
    return () => observer.disconnect();
  }, []);
  return { measure, space };
}
