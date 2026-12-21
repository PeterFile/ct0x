import { useEffect, useMemo, useState } from "react";
import { channelPath, projectPath, query } from "../../api/client";
import { readPages } from "../../api/queries";
import type { Message, RunChanges, Scope } from "../../api/types";

export type ChangeScope = Scope & { scopeRevision: number };
type ChangeIndex = Map<string, RunChanges[]>;

export function useReplyChanges(scope: ChangeScope | undefined, items: Message[], revision: number, live: boolean) {
  const path = scope?.channel_id ? channelPath(scope) : "";
  const project = scope?.project_id;
  const channel = scope?.channel_id;
  const access = scope?.scopeRevision;
  const members = useMemo(() => new Map(items.filter(message => message.source_kind === "member" && channelPath(message) === path)
    .map(message => [message.id, message.sender_id])), [items, path]);
  const ids = [...members.keys()].join(",");
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ path: string; access?: number; runs?: RunChanges[]; error?: boolean; retrying?: boolean }>();

  useEffect(() => {
    if (!ids || !project || !channel) return;
    const controller = new AbortController();
    const { signal } = controller;
    const list = ids.split(",");
    async function load(endpoint: string) {
      const runs: RunChanges[] = [];
      for (let i = 0; i < list.length; i += 50) {
        const url = query(endpoint, { channel_id: channel, message_ids: list.slice(i, i + 50).join(",") });
        runs.push(...await readPages<RunChanges>(url, signal));
        if (signal.aborted) return;
      }
      setResult({ path, access, runs });
    }
    load(projectPath(project) + "/changes").catch(() => {
      if (!signal.aborted) setResult({ path, access, error: true });
    });
    return () => controller.abort();
  }, [project, channel, path, access, ids, revision, live, attempt]);

  const current = result?.path === path && result.access === access ? result : undefined;
  const byMessage = useMemo(() => {
    const index: ChangeIndex = new Map();
    for (const run of current?.runs ?? []) {
      const id = run.reply_message_id;
      if (!id || !run.files?.length || channelPath(run) !== path || members.get(id) !== run.member_id) continue;
      index.set(id, [...(index.get(id) ?? []), run]);
    }
    return index;
  }, [current, members, path]);
  function retry() {
    if (!current?.error || current.retrying) return;
    setResult({ ...current, retrying: true });
    setAttempt(n => n + 1);
  }
  return { byMessage, error: !!ids && current?.error, retrying: current?.retrying, retry };
}
