import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import MediaPreview from "./MediaPreview";
import type { PreviewMark, PreviewSource } from "./preview";

function sample(path: string, version = 1): PreviewSource {
  return {
    version: {
      id: "v" + version, version, path, digest: "hash" + version, size: 10,
      artifact_id: "asset", project_id: "p", channel_id: "c", member_id: "m",
      run_id: "r", source: "native", created_at: "2026-01-03",
    },
    url: "/assets/" + version, resourceURL: () => "",
  };
}

function loadedMedia(media: HTMLMediaElement, duration: number) {
  const pause = vi.fn();
  Object.defineProperties(media, {
    duration: { value: duration },
    pause: { value: pause },
    videoWidth: { value: 1280 },
    videoHeight: { value: 720 },
  });
  fireEvent.loadedMetadata(media);
  return pause;
}

function imageReady(root: HTMLElement, width: number, height: number) {
  const image = within(root).getByRole("img", { hidden: true });
  Object.defineProperties(image, { naturalWidth: { value: width }, naturalHeight: { value: height } });
  fireEvent.load(image);
}

const btn = (name: string) => screen.getByRole("button", { name });

describe("媒体版本审阅", () => {
  it("以实际图片为坐标原点，框选反向拖动并保留原始版本", () => {
    const onAnnotate = vi.fn();
    render(<MediaPreview {...sample("海报.png", 2)} compare={sample("海报.png")} onAnnotate={onAnnotate} />);
    const old = screen.getByRole("region", { name: "第 1 版预览" });
    imageReady(old, 1600, 900);
    fireEvent.click(within(old).getByRole("button", { name: "原始尺寸" }));
    expect(within(old).getByRole("button", { name: "原始尺寸" })).toHaveTextContent("100%");
    fireEvent.click(within(old).getByRole("button", { name: "点选或框选" }));
    const layer = within(old).getByLabelText(/点选位置/);
    Object.defineProperties(layer, {
      getBoundingClientRect: { value: () => new DOMRect(40, 30, 800, 450) },
      setPointerCapture: { value: vi.fn() },
    });
    fireEvent.pointerDown(layer, { isPrimary: true, pointerId: 2, button: 0, clientX: 640, clientY: 390 });
    fireEvent.pointerUp(layer, { pointerId: 2, clientX: 240, clientY: 120 });
    expect(onAnnotate).toHaveBeenCalledWith(expect.objectContaining({
      kind: "region", x: .25, y: .2, width: .5, height: expect.closeTo(.6), fingerprint: "hash1",
    }), "v1");
  });

  it("只显示当前版本的独立点位，换版后不把旧批注当成已定位", () => {
    const marks: PreviewMark[] = [1, 1, 2].map((v, i) => ({
      version_id: "v" + v, id: "id" + i,
      anchor: { kind: "point", label: "位置" + i, x: 0, y: i / 4, fingerprint: "hash" + v },
    }));
    const onSelectMark = vi.fn(), onLocation = vi.fn();
    const props = { marks, onSelectMark, onLocation, onAnnotate: vi.fn(), focus: marks[0] };
    const { container, rerender } = render(<MediaPreview {...props} {...sample("图.png")} />);
    imageReady(container, 1024, 768);
    expect(screen.getAllByRole("button", { name: /查看批注/ })).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: /位置1/ }));
    expect(onSelectMark).toHaveBeenCalledWith("id1");
    expect(onLocation).toHaveBeenLastCalledWith("original");
    fireEvent.click(btn("隐藏标记"));
    expect(screen.queryByRole("button", { name: /查看批注/ })).not.toBeInTheDocument();
    fireEvent.click(btn("显示标记"));
    expect(screen.getAllByRole("button", { name: /查看批注/ })).toHaveLength(2);
    rerender(<MediaPreview {...props} {...sample("图.png", 2)} />);
    imageReady(container, 854, 480);
    expect(screen.getAllByRole("button", { name: /查看批注/ })).toHaveLength(1);
    expect(onLocation).toHaveBeenLastCalledWith("uncertain");
    expect(screen.queryByRole("button", { name: /位置0/ })).not.toBeInTheDocument();
  });

  it("保留时间点 0，区间按实际播放位置而非未提交输入记录", () => {
    const onAnnotate = vi.fn();
    render(<MediaPreview {...sample("配乐.wav")} onAnnotate={onAnnotate} />);
    const audio = screen.getByLabelText("配乐.wav") as HTMLAudioElement;
    const pause = loadedMedia(audio, 11);
    fireEvent.click(btn("批注时间点"));
    expect(onAnnotate).toHaveBeenLastCalledWith(expect.objectContaining({ kind: "time", start: 0 }), "v1");
    fireEvent.click(btn("设为起点"));
    fireEvent.click(btn("批注区间（从 0 秒）"));
    expect(onAnnotate).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status")).toHaveTextContent("请先移动播放位置");
    fireEvent.change(screen.getByLabelText("定位到秒"), { target: { value: "1.235" } });
    fireEvent.click(btn("定位"));
    expect(audio.currentTime).toBe(1.235);
    fireEvent.change(screen.getByLabelText("定位到秒"), { target: { value: "5.001" } });
    fireEvent.change(screen.getByLabelText("播放速度"), { target: { value: "1.5" } });
    expect(audio.playbackRate).toBe(1.5);
    fireEvent.click(btn("批注区间（从 0 秒）"));
    expect(onAnnotate).toHaveBeenLastCalledWith(expect.objectContaining({ kind: "time", start: 0, end: 1.235 }), "v1");
    expect(pause).toHaveBeenCalled();
  });

  it("明确对齐另一版，不把较短版本的尾帧冒充同一时间", () => {
    render(<MediaPreview {...sample("新.mp4", 2)} compare={sample("旧.mp4")} onAnnotate={vi.fn()} />);
    const old = screen.getByLabelText("旧.mp4") as HTMLVideoElement;
    const current = screen.getByLabelText("新.mp4") as HTMLVideoElement;
    loadedMedia(old, 6);
    loadedMedia(current, 10);
    const align = within(screen.getByRole("region", { name: "第 2 版预览" })).getByRole("button", { name: "对齐另一版" });
    current.currentTime = 5.307;
    fireEvent.click(align);
    expect(old.currentTime).toBe(5.307);
    current.currentTime = 7;
    fireEvent.click(align);
    expect(old.currentTime).toBe(5.307);
    expect(screen.getByRole("status")).toHaveTextContent("此版本没有对应时间");
    fireEvent.error(old);
    expect(screen.getByRole("alert")).toHaveTextContent("无法播放");
    expect(screen.getByLabelText("新.mp4")).toBe(current);
  });
});
