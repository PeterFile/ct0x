export const scrollRevealMs = 800;
export const scrollRailMedia = "(hover: hover) and (pointer: fine) and (forced-colors: none)";

export function scrollThumb(viewport: number, content: number, track: number) {
  const length = Math.min(track * .4, Math.max(32, track * viewport / content));
  return { length, travel: track - length, range: content - viewport };
}

export function observeAutoHide(update: (auto: boolean) => void) {
  const host = document.createElement("div");
  host.style.cssText = "position:fixed;visibility:hidden;top:0;left:0";
  const probe = document.createElement("div");
  probe.style.cssText = "width:40px;height:40px;overflow:scroll";
  host.attachShadow({ mode: "closed" }).append(probe);
  document.body.append(host);
  const measure = () => update(probe.clientWidth === probe.offsetWidth);
  const observer = new ResizeObserver(measure);
  observer.observe(probe);
  measure();
  return () => {
    observer.disconnect();
    host.remove();
  };
}
