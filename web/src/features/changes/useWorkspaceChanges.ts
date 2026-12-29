import { useCallback, useEffect, useRef, useState } from "react";
import { watchStreamConnection } from "../../api/events";
import type { WorkspaceChanges } from "../../api/types";
import { id, type ApiRequest } from "../operations/shared";

export type WorkspaceChangesState = {
  data?: WorkspaceChanges;
  loading: boolean;
  error?: string;
  animate: boolean;
  enteringKeys: ReadonlySet<string>;
  retry: () => void;
};

export function useWorkspaceChanges({
  projectId,
  revision,
  readOnly,
  request,
}: {
  projectId?: string;
  revision: number;
  readOnly?: boolean;
  request: ApiRequest;
}): WorkspaceChangesState {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<{
    projectId?: string;
    data?: WorkspaceChanges;
    error?: string;
    settledRevision?: number;
    settledAttempt?: number;
    animate: boolean;
    enteringKeys: ReadonlySet<string>;
  }>({ animate: false, enteringKeys: new Set() });

  const initializedRef = useRef<string | undefined>(undefined);
  const seenKeysRef = useRef<Set<string>>(new Set());
  const turnRef = useRef<string | undefined>(undefined);
  const frameRef = useRef(0);
  const seqRef = useRef<number>(-1);
  const liveRef = useRef<boolean>(false);

  const applySnapshot = useCallback((project: string, next: WorkspaceChanges, fromStream: boolean, meta?: { revision: number; attempt: number }) => {
    const normalized: WorkspaceChanges = { ...next, files: next.files ?? [] };
    if (fromStream && initializedRef.current === project && normalized.sequence > 0 && normalized.sequence < seqRef.current) {
      return;
    }

    const firstForProject = initializedRef.current !== project;
    const turnSwitched = !normalized.is_git && turnRef.current !== undefined && Boolean(normalized.turn_id) && normalized.turn_id !== turnRef.current;

    if (firstForProject) {
      initializedRef.current = project;
      turnRef.current = normalized.turn_id;
      seqRef.current = normalized.sequence;
      liveRef.current = normalized.live;
      seenKeysRef.current = new Set(normalized.files.map(file => file.key));
      setState({
        projectId: project,
        data: normalized,
        error: undefined,
        settledRevision: meta?.revision,
        settledAttempt: meta?.attempt,
        animate: false,
        enteringKeys: new Set(),
      });
      return;
    }

    const wasLive = liveRef.current;
    const seqAdvanced = normalized.sequence > seqRef.current;
    if (turnSwitched) {
      seenKeysRef.current = new Set();
    }
    turnRef.current = normalized.turn_id;
    liveRef.current = normalized.live;
    if (normalized.sequence >= seqRef.current || turnSwitched) {
      seqRef.current = normalized.sequence;
    }

    const entering = new Set<string>();
    const shouldAnimate = normalized.live || (fromStream && (wasLive || seqAdvanced || turnSwitched));
    for (const file of normalized.files) {
      if (!seenKeysRef.current.has(file.key)) {
        seenKeysRef.current.add(file.key);
        if (shouldAnimate) entering.add(file.key);
      }
    }

    setState(previous => {
      let nextEntering: ReadonlySet<string>;
      if (turnSwitched) {
        nextEntering = entering;
      } else if (entering.size > 0) {
        const merged = new Set(previous.enteringKeys);
        for (const key of entering) merged.add(key);
        nextEntering = merged;
      } else {
        nextEntering = previous.enteringKeys;
      }
      return {
        projectId: project,
        data: normalized,
        error: undefined,
        settledRevision: meta ? meta.revision : previous.settledRevision,
        settledAttempt: meta ? meta.attempt : previous.settledAttempt,
        animate: shouldAnimate,
        enteringKeys: nextEntering,
      };
    });
  }, []);

  useEffect(() => {
    if (!projectId) {
      initializedRef.current = undefined;
      seenKeysRef.current = new Set();
      turnRef.current = undefined;
      seqRef.current = -1;
      liveRef.current = false;
      return;
    }
    if (initializedRef.current !== projectId) {
      seenKeysRef.current = new Set();
      turnRef.current = undefined;
      seqRef.current = -1;
      liveRef.current = false;
    }

    const controller = new AbortController();
    const frame = frameRef.current;
    const path = `/api/v1/projects/${id(projectId)}/workspace-changes`;
    request<WorkspaceChanges>(path, { signal: controller.signal }).then(
      data => {
        if (controller.signal.aborted || frame !== frameRef.current) return;
        applySnapshot(projectId, data, false, { revision, attempt });
      },
      cause => {
        if (controller.signal.aborted || frame !== frameRef.current) return;
        const message = typeof cause === "object" && cause !== null && "problem" in cause
          ? (cause as { problem?: { message?: string } }).problem?.message || "无法读取变更。"
          : "无法读取变更。";
        setState(previous => ({
          projectId,
          data: previous.projectId === projectId ? previous.data : undefined,
          error: message,
          settledRevision: revision,
          settledAttempt: attempt,
          animate: false,
          enteringKeys: new Set(),
        }));
      },
    );
    return () => controller.abort();
  }, [projectId, revision, attempt, request, applySnapshot]);

  useEffect(() => {
    if (!projectId || readOnly || typeof EventSource === "undefined") return;
    let source: EventSource | undefined;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let delay = 800;

    function connect() {
      const streamUrl = `/api/v1/projects/${id(projectId!)}/workspace-changes/stream`;
      const connection = new EventSource(streamUrl);
      source = connection;
      let first = true;
      connection.onopen = () => {
        if (source === connection) delay = 800;
      };
      connection.addEventListener("workspace_changes", ((event: MessageEvent<string>) => {
        if (source !== connection) return;
        try {
          const parsed = JSON.parse(event.data) as WorkspaceChanges;
          if (parsed && parsed.project_id === projectId) {
            if (first && parsed.sequence < seqRef.current) initializedRef.current = undefined;
            first = false;
            frameRef.current++;
            applySnapshot(projectId, parsed, true);
          }
        } catch {}
      }) as EventListener);
      connection.onerror = () => {
        if (source !== connection) return;
        source = undefined;
        connection.close();
        retryTimer = setTimeout(connect, delay);
        delay = Math.min(delay * 2, 15_000);
      };
    }

    function stop() {
      clearTimeout(retryTimer);
      source?.close();
      source = undefined;
    }
    const unwatch = watchStreamConnection(visible => {
      stop();
      if (visible) connect();
    });
    if (!document.hidden) connect();
    return () => {
      unwatch();
      stop();
    };
  }, [projectId, readOnly, applySnapshot]);

  const sameProject = state.projectId === projectId;
  const settled = sameProject && state.settledRevision === revision && state.settledAttempt === attempt;
  const loading = Boolean(projectId) && !settled && !state.data;
  const retry = useCallback(() => {
    if (projectId) setAttempt(n => n + 1);
  }, [projectId]);

  return {
    data: sameProject ? state.data : undefined,
    loading,
    error: sameProject ? state.error : undefined,
    animate: sameProject ? state.animate : false,
    enteringKeys: sameProject ? state.enteringKeys : new Set(),
    retry,
  };
}
