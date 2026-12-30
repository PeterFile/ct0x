import { createContext, useCallback, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { isClient } from "../../api/clientState";
import { request } from "../../api/client";
import type { EventType, Scope } from "../../api/types";
import { Button } from "../../ui/Button";
import { deferredDialog } from "../../ui/deferredView";
import { viewIndex } from "../../viewLink";
import type { ArtifactVersion } from "./preview";

export type ArtifactTarget = {
  project_id: string;
  channel_id?: string;
  task_id?: string;
  run_id?: string;
  file_key?: string;
};

export type ArtifactJump = (version: ArtifactVersion, destination: "message" | "task" | "run" | "request") => void;
type Open = (target: ArtifactTarget, trigger?: HTMLElement | null, onLeave?: () => void) => void;

const Navigation = createContext<Open | null>(null);
const ArtifactWorkspace = deferredDialog("产物", () => import("./ArtifactWorkspace"));

export function useOpenArtifacts() {
  return useContext(Navigation);
}

export function ArtifactLink({ target, children, onLeave }: { target: ArtifactTarget; children: ReactNode; onLeave?: () => void }) {
  const open = useOpenArtifacts();
  if (!open) return null;
  return <Button variant="link" aria-haspopup="dialog" onClick={event => open(target, event.currentTarget, onLeave)}>{children}</Button>;
}

export function ArtifactNavigation({ children, onJump, revision }: {
  children: ReactNode;
  onJump: ArtifactJump;
  revision: (type: EventType, scope: Scope) => number;
}) {
  const [target, setTarget] = useState<ArtifactTarget | undefined>(() => isClient ? undefined : history.state?.awArtifacts);
  const trigger = useRef<HTMLElement | null>(null);
  const next = useRef<(() => void) | undefined>(undefined);
  const leave = useRef<(() => void) | undefined>(undefined);
  const open = useCallback<Open>((target, button, onLeave) => {
    trigger.current = button ?? null;
    leave.current = onLeave;
    history.pushState({ ...history.state, awIndex: viewIndex() + 1, awArtifacts: target }, "");
    setTarget(target);
  }, []);
  useLayoutEffect(() => {
    if (isClient) return;
    const origin = viewIndex() - 1;
    function pop(event: PopStateEvent) {
      const entry = event.state?.awArtifacts;
      if (!target && !entry) return;
      if (entry || event.state?.awIndex === undefined || viewIndex() === origin) event.stopImmediatePropagation();
      setTarget(entry);
      const navigate = next.current;
      next.current = undefined;
      if (!entry) navigate?.();
    }
    window.addEventListener("popstate", pop, true);
    return () => window.removeEventListener("popstate", pop, true);
  }, [target]);
  if (isClient) return children;
  const project = target && { project_id: target.project_id };
  return <Navigation value={open}>
    {children}
    {target && project && <ArtifactWorkspace target={target} trigger={trigger.current} request={request}
      revision={revision("turn", project)}
      access={revision("project", project) + revision("channel", project) + revision("member", project)}
      onClose={() => history.back()}
      onJump={(version, destination) => {
        next.current = () => {
          leave.current?.();
          onJump(version, destination);
        };
        history.back();
      }} />}
  </Navigation>;
}
