import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { Artifact, ArtifactVersion } from "../../api/types";
import type { ApiRequest } from "./shared";

it("保留打开编辑器时的成果基版，并以刷新后的版本开始下一次发布", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const channel = "/api/v1/projects/project/channels/channel";
  const path = channel + "/artifacts";
  const artifact: Artifact = {
    id: "artifact", ...scope, name: "交付报告", current_version_id: "v1", created_at: "2026-12-02",
  };
  const version = (id: string, base: string | undefined, observed: string | undefined, applied: boolean): ArtifactVersion => ({
    id, artifact_id: artifact.id, author_id: "user", blob_hash: "hash", size: 7, created_at: "2026-12-02",
    expected_version_id: base, observed_version_id: observed, applied,
  });
  const first = version("v1", undefined, undefined, true);
  const remote = version("v2", first.id, first.id, true);
  const conflict = version("conflict", first.id, remote.id, false);
  const next = version("v3", remote.id, remote.id, true);
  let versions = [first];
  const request = vi.fn(async (endpoint: string, options?: Parameters<ApiRequest>[1]) => {
    if (endpoint === path && options?.method === "POST") {
      const isDraft = (options.body as { content: string }).content === "基于初稿的编辑";
      const result = isDraft ? conflict : next;
      versions = [result, ...versions];
      if (!isDraft) artifact.current_version_id = next.id;
      return result;
    }
    if (endpoint === path) return { items: [{ ...artifact }] };
    if (endpoint === path + "/artifact/versions") return { items: versions };
    if (endpoint === channel + "/threads") return { items: [] };
    if (endpoint.endsWith("/content")) {
      return { version: versions.find(item => endpoint.endsWith("/" + item.id + "/content")), content: "已发布正文", encoding: "utf-8" };
    }
    throw new Error(endpoint);
  });
  const panel = (revision: number) =>
    <OperationsPanel section="artifacts" scope={scope} revision={revision} members={[]} request={request as ApiRequest} />;
  const { rerender } = render(panel(0));
  fireEvent.click(await screen.findByRole("button", { name: artifact.name }));
  const detail = within(screen.getByRole("region", { name: "成果详情" }));
  const open = () => fireEvent.click(detail.getByText("发布新版本", { exact: true }));
  const submit = () => fireEvent.click(detail.getByRole("button", { name: "发布成果版本" }));
  const body = () => detail.getByRole("textbox", { name: "成果正文" });
  expect(await detail.findByRole("heading", { name: "版本正文" })).toBeVisible();
  open();
  fireEvent.change(body(), { target: { value: "基于初稿的编辑" } });

  versions = [remote, first];
  artifact.current_version_id = remote.id;
  rerender(panel(1));
  await waitFor(() => expect(request.mock.calls.some(([endpoint]) => endpoint.endsWith("/v2/content"))).toBe(true));
  open();
  open();
  expect(body()).toHaveValue("基于初稿的编辑");
  submit();
  await waitFor(() => expect(request).toHaveBeenCalledWith(path, {
    method: "POST", body: { artifact_id: artifact.id, name: artifact.name, content: "基于初稿的编辑", expected_version_id: first.id },
  }));
  expect(await screen.findByText(/版本冲突/)).toBeVisible();
  expect(await detail.findByRole("button", { name: /^冲突版本/ })).toBeVisible();
  expect(detail.getByRole("button", { name: /^当前版本/ })).toBeVisible();

  open();
  expect(body()).toHaveValue("");
  fireEvent.change(body(), { target: { value: "基于乙版本的编辑" } });
  submit();
  await waitFor(() => expect(request).toHaveBeenCalledWith(path, {
    method: "POST", body: { artifact_id: artifact.id, name: artifact.name, content: "基于乙版本的编辑", expected_version_id: remote.id },
  }));
  await waitFor(() => expect(request.mock.calls.some(([endpoint]) => endpoint.endsWith("/v3/content"))).toBe(true));
});
