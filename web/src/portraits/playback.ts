import { createContext, useContext, useLayoutEffect, useState, type RefObject } from "react";

type Candidate = {
  visible: boolean;
  rank: () => number;
  setPlaying: (playing: boolean) => void;
};

export function createPlayback() {
  const members = new Map<string, Set<Candidate>>();
  let order = 2;

  return (member: string, host: SVGSVGElement, setPlaying: Candidate["setPlaying"], active = false) => {
    const group = members.get(member) ?? new Set<Candidate>();
    members.set(member, group);
    const region = host.closest<HTMLElement>(".member-work, .member-work-summary, .live-progress, .member-row, .live-run");
    const target = region ?? host.closest("button") ?? host;
    const priority = region?.matches(".member-work") ? Infinity : region?.matches(".live-progress") ? 2 :
      host.closest(".avatar-group") ? 0 : 1;
    let pointed = active || target.matches(":hover") ? ++order : 0;
    let focused = target.contains(document.activeElement) ? ++order : 0;
    const candidate = { visible: true, rank: () => Math.max(priority, pointed, focused), setPlaying };
    group.add(candidate);

    function choose() {
      let selected: Candidate | undefined;
      for (const item of group) {
        if (item.visible && (!selected || item.rank() > selected.rank())) selected = item;
      }
      for (const item of group) item.setPlaying(item === selected);
    }

    function pointer(event: Event) {
      if ((event as PointerEvent).pointerType === "touch") return;
      pointed = event.type === "pointerenter" ? ++order : 0;
      choose();
    }

    function focus(event: Event) {
      const related = (event as FocusEvent).relatedTarget;
      if (related instanceof Node && target.contains(related)) return;
      focused = event.type === "focusin" ? ++order : 0;
      choose();
    }

    const observer = typeof IntersectionObserver === "undefined" ? null : new IntersectionObserver(entries => {
      const visible = entries.at(-1)?.isIntersecting ?? false;
      if (candidate.visible !== visible) {
        candidate.visible = visible;
        choose();
      }
    });
    observer?.observe(host);
    const pointers = ["pointerenter", "pointerleave", "pointercancel"];
    for (const event of pointers) target.addEventListener(event, pointer);
    target.addEventListener("focusin", focus);
    target.addEventListener("focusout", focus);
    choose();
    return () => {
      observer?.disconnect();
      for (const event of pointers) target.removeEventListener(event, pointer);
      target.removeEventListener("focusin", focus);
      target.removeEventListener("focusout", focus);
      group.delete(candidate);
      if (group.size) choose();
      else members.delete(member);
    };
  };
}

export const Playback = createContext<ReturnType<typeof createPlayback> | null>(null);

export function usePlayback(host: RefObject<SVGSVGElement | null>, member?: string, active = false) {
  const register = useContext(Playback);
  const [playing, setPlaying] = useState(false);
  useLayoutEffect(() => {
    if (register && member && host.current) return register(member, host.current, setPlaying, active);
    setPlaying(false);
  }, [register, host, member, active]);
  return !register || !member || playing;
}
