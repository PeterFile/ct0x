import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { RunChanges } from "../../api/types";

export type ChangePlacement = "chat" | "project";
type Entry = {
  placement: ChangePlacement;
  button: HTMLButtonElement;
  run: RunChanges;
  setCompact: (value: boolean) => void;
};
type Group = { entries: Set<Entry>; stop?: () => void };
const Registry = createContext<Map<string, Group> | null>(null);

export function ChangeVisibility({ children }: { children: ReactNode }) {
  const [groups] = useState(() => new Map<string, Group>());
  return <Registry value={groups}>{children}</Registry>;
}

export function sameChange(a: RunChanges, b: RunChanges) {
  if (!a.project_id || !a.channel_id || !a.member_id || !a.run_id || !a.reply_message_id ||
    !a.run_state || !a.files.length || !a.files.every(file => file.key && file.path)) return false;
  if (a.source !== "native" && !(a.source === "worktree" && a.revision && a.attempt_id && a.task_id)) return false;
  return JSON.stringify(a) === JSON.stringify(b);
}

function unobscured(button: HTMLButtonElement) {
  const { top, bottom, left, right, width, height } = button.getBoundingClientRect();
  if (width < 8 || height < 8 || top < 0 || bottom > innerHeight || left < 0 || right > innerWidth) return false;
  return [[left + 4, top + 4], [right - 4, top + 4], [left + 4, bottom - 4], [right - 4, bottom - 4],
    [left + width / 2, top + height / 2]].every(([x, y]) => button.contains(document.elementFromPoint(x, y)));
}

function watchPair(entries: Set<Entry>) {
  if (entries.size !== 2 || typeof IntersectionObserver === "undefined") return;
  const chat = [...entries].find(item => item.placement === "chat");
  const project = [...entries].find(item => item.placement === "project");
  if (!chat || !project || !sameChange(chat.run, project.run)) return;
  const visible = new Set<Element>();
  let frame = 0;
  let stopped = false;
  const measure = () => {
    frame = 0;
    if (!stopped) chat.setCompact(visible.size === 2 && unobscured(project.button) && unobscured(chat.button));
  };
  const schedule = () => { if (!frame) frame = requestAnimationFrame(measure); };
  const observer = new IntersectionObserver(changes => {
    for (const entry of changes) {
      if (entry.isIntersecting && entry.intersectionRatio === 1) visible.add(entry.target);
      else visible.delete(entry.target);
    }
    schedule();
  }, { threshold: 1 });
  observer.observe(chat.button);
  observer.observe(project.button);
  document.addEventListener("scroll", schedule, true);
  document.addEventListener("toggle", schedule, true);
  document.addEventListener("close", schedule, true);
  document.addEventListener("focusin", schedule, true);
  window.addEventListener("resize", schedule);
  return () => {
    stopped = true;
    observer.disconnect();
    document.removeEventListener("scroll", schedule, true);
    document.removeEventListener("toggle", schedule, true);
    document.removeEventListener("close", schedule, true);
    document.removeEventListener("focusin", schedule, true);
    window.removeEventListener("resize", schedule);
    cancelAnimationFrame(frame);
    chat.setCompact(false);
  };
}

export function useChangeVisibility(run: RunChanges, placement?: ChangePlacement) {
  const groups = useContext(Registry);
  const ref = useRef<HTMLButtonElement>(null);
  const [compact, setCompact] = useState(false);
  useLayoutEffect(() => {
    const button = ref.current;
    if (!groups || !placement || !button || !button.querySelector(".change-counts")) return;
    const group: Group = groups.get(run.run_id) ?? { entries: new Set() };
    groups.set(run.run_id, group);
    const entry = { placement, button, run, setCompact };
    group.stop?.();
    group.entries.add(entry);
    group.stop = watchPair(group.entries);
    return () => {
      group.stop?.();
      group.entries.delete(entry);
      group.stop = watchPair(group.entries);
      if (!group.entries.size) groups.delete(run.run_id);
    };
  }, [groups, placement, run]);
  return { ref, compact };
}
