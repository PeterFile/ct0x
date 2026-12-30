import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import TablePreview from "./TablePreview";
import { readDelimited } from "./tableRead";
import { anchorFor, cellAt } from "./tableModel";
import type { PreviewSource } from "./preview";

function source(version: number): PreviewSource {
  return {
    version: { id: "v" + version, project_id: "p", channel_id: "c", artifact_id: "f", run_id: "r", member_id: "m",
      path: "数据.csv", version, created_at: "", source: "native", size: 80 },
    url: "/v" + version, resourceURL: () => "",
  };
}

function book(text: string) {
  return readDelimited(new TextEncoder().encode(text), false);
}

const old = book("编号,城市,金额\nA,北京,12\nB,上海,18");
const latest = book("城市,金额,编号\n上海,18,B\n北京,15,A");

function readers() {
  const pending = new Map<string, Worker>();
  vi.stubGlobal("Worker", class {
    postMessage({ url }: { url: string }) { pending.set(url, this as unknown as Worker); }
    terminate() {}
  });
  vi.stubGlobal("ResizeObserver", class {
    observe() {}
    disconnect() {}
  });
  return pending;
}

afterEach(() => vi.unstubAllGlobals());

it("双版读取时不提前判断版本增删，跨版本重排按原键定位，分别备注旧区域和新值", () => {
  const pending = readers();
  const annotate = vi.fn(), location = vi.fn();
  const focus = { id: "m", anchor: anchorFor(old.sheets[0], cellAt(1, 2)), version_id: "v1" };
  render(<TablePreview {...source(2)} compare={source(1)} onAnnotate={annotate} onLocation={location} focus={focus} />);
  const deliver = (id: string, value: typeof old) => pending.get(id)!.onmessage!(new MessageEvent("message", { data: { book: value } }));
  act(() => deliver("/v1", old));
  expect(screen.queryByText(/移除/)).toBeNull();
  expect(location).not.toHaveBeenCalled();
  act(() => deliver("/v2", latest));
  const a = within(screen.getByRole("region", { name: "第 1 版 数据" }));
  const b = within(screen.getByRole("region", { name: "第 2 版 数据" }));
  expect(location).toHaveBeenCalledWith("located");
  expect(b.getByLabelText("单元格或区域")).toHaveValue("B3");
  expect(screen.getByText(/表头顺序变化/)).toBeVisible();
  fireEvent.click(b.getByRole("button", { name: "批注" }));
  expect(annotate).toHaveBeenCalledWith(expect.objectContaining({ kind: "cell", row: 3, col: 2, quote: "15" }), "v2");
  fireEvent.click(a.getByRole("gridcell", { name: "B2 北京" }));
  fireEvent.click(a.getByRole("button", { name: "选区域" }));
  fireEvent.click(a.getByRole("gridcell", { name: "C3 18" }));
  fireEvent.click(a.getByRole("button", { name: "批注" }));
  expect(annotate).toHaveBeenCalledWith(expect.objectContaining({ kind: "range", row: 2, col: 2, endRow: 3, endCol: 3 }), "v1");
  fireEvent.click(screen.getByRole("button", { name: "下一处" }));
  expect(b.getByLabelText("单元格或区域")).toHaveValue("A1");
});
