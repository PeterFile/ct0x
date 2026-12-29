import { StrictMode } from "react";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import { createAvatar, paintOf } from "@ronglecat/avatar-engine";
import { afterEach, expect, it, vi } from "vitest";
import { Avatar, AvatarGroup, MemberIdentities } from "../Avatar";
import { defaultAppearance, shapes, tints } from "./appearance";
import { Portrait, type AvatarMood } from "./Portrait";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function motionPreference(reduced: boolean) {
  const media = Object.assign(new EventTarget(), { matches: reduced });
  vi.stubGlobal("matchMedia", () => media);
  return (matches: boolean) => act(() => {
    media.matches = matches;
    media.dispatchEvent(new Event("change"));
  });
}

function frameClock() {
  const pending = new Map<number, FrameRequestCallback>();
  let tick = 0;
  let id = 0;
  const now = () => tick * 1000 / 60;
  vi.spyOn(performance, "now").mockImplementation(now);
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    pending.set(++id, callback);
    return id;
  });
  vi.stubGlobal("cancelAnimationFrame", (handle: number) => pending.delete(handle));
  return {
    pending,
    advance(frames: number) {
      for (let n = 0; n < frames; n++) {
        tick++;
        const callbacks = Array.from(pending.values());
        pending.clear();
        callbacks.forEach(callback => callback(now()));
      }
    },
  };
}

it.each(shapes)("$name 在减少动效时保留空闲、工作和回复的定格图", async shape => {
  motionPreference(true);
  const appearance = { shape, tint: tints[2] };
  const { container } = render(<>
    <Portrait appearance={appearance} size={36} mood="idle" />
    <Portrait appearance={appearance} size={36} mood="working" />
    <Portrait appearance={appearance} size={36} mood="responding" />
  </>);
  const faces = Array.from(container.querySelectorAll(".avatar-art"));
  await waitFor(() => {
    expect(new Set(faces.map(face => face.querySelector("path")?.getAttribute("d"))).size).toBe(3);
  });
  for (const face of faces) {
    expect(face.querySelector("svg")).toBeNull();
    expect(face).toHaveAttribute("data-shape", shape.id);
    expect(face).toHaveAttribute("fill", shape.id === "pumpkin" ? "#FF6700" : appearance.tint.color);
  }
  if (shape.id === "blob") {
    faces.forEach(face => expect(face.querySelector("path")).toHaveAttribute("fill-rule", "evenodd"));
    return;
  }
  const masks = faces.map(face => face.querySelector("mask")!.id);
  expect(new Set(masks).size).toBe(3);
  faces.forEach((face, index) => {
    expect(face.querySelector("[mask]")).toHaveAttribute("mask", `url(#${masks[index]})`);
    expect(face.querySelectorAll("mask path[d]")).toHaveLength(2);
  });
});

it("减少动效时思考的三点、等待的五个环绕点和待答的感叹号共用成员自己的中心轮廓", async () => {
  motionPreference(true);
  const appearance = defaultAppearance("a");
  const { container, rerender } = render(<Portrait appearance={appearance} size={22} mood="thinking" />);
  const center = () => container.querySelector(".avatar-core path")?.getAttribute("d");
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(2);
  expect(container.querySelector(".avatar-core > *")).toBeInTheDocument();
  expect(container.querySelector(".avatar-eyes")).toBeNull();
  await waitFor(() => expect(center()).toMatch(/^M/));
  const core = center();
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(2);
  expect(container.querySelector(".avatar-eyes")).toBeNull();
  rerender(<Portrait appearance={appearance} size={22} mood="waiting" />);
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(5);
  expect(center()).toBe(core);
  rerender(<Portrait appearance={appearance} size={22} mood="question" />);
  expect(container.querySelector(".avatar-symbol circle")).toBeNull();
  expect(container.querySelector(".avatar-symbol path")).toHaveAttribute("d");
  expect(center()).toBe(core);
  const other = defaultAppearance("b");
  rerender(<Portrait appearance={other} size={22} mood="waiting" />);
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(5);
  rerender(<Portrait appearance={other} size={22} mood="question" />);
  expect(container.querySelector(".avatar-symbol path")).toHaveAttribute("d");
  await waitFor(() => expect(center()).toMatch(/^M/));
  expect(center()).not.toBe(core);
});

it("按成员 ID 连续播放各个状态，切换时与同一时间的参考画面保持一致", async () => {
  const clock = frameClock();
  const id = "avatar-test";
  const avatar = (mood: AvatarMood) => <StrictMode><Avatar id={id} size={36} mood={mood} /></StrictMode>;
  const { container, rerender, unmount } = render(avatar("idle"));
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  const host = container.querySelector(".avatar-art")!;
  expect(host.innerHTML).not.toContain(id);
  const reference = document.createElement("div");
  const driver = createAvatar(reference, {
    id: host.querySelector("svg")!.id, seed: id, shape: "cloud", color: "blue", state: "idle", size: 36,
  });
  const check = (frames: number) => {
    clock.advance(frames);
    expect(host.innerHTML).toBe(reference.innerHTML);
  };
  check(30);
  check(60);
  for (const [mood, state] of [
    ["thinking", "thinking"], ["working", "working"], ["responding", "streaming"],
    ["waiting", "waiting"], ["question", "alerting"], ["blocked", "blocked"],
    ["completed", "finished"], ["unknown", "sleeping"], ["idle", "idle"],
  ] as const) {
    rerender(avatar(mood));
    driver.setState(state);
    expect(host).toHaveAttribute("data-mood", mood);
    check(1);
    check(32);
  }
  driver.destroy();
  unmount();
  expect(clock.pending.size).toBe(0);
});

it.each([
  { seed: "member-11", size: 72, mood: "idle", edge: 27, holes: 1 },
  { seed: "member-15", size: 36, mood: "working", edge: 59, holes: 0 },
] as const)("圆团在 $size 像素下转到侧面时裁剪双眼，转回正面后双眼重新可见", async ({ seed, size, mood, edge, holes }) => {
  const clock = frameClock();
  const appearance = { shape: shapes[0], tint: tints[2] };
  const { container } = render(<Portrait appearance={appearance} size={size} mood={mood} seed={seed} />);
  const path = () => container.querySelector(".avatar-art > svg path");
  await waitFor(() => expect(path()).toHaveAttribute("fill-rule", "evenodd"));
  const outline = () => path()!.getAttribute("d")!;
  clock.advance(edge - 1);
  expect(outline().match(/M/g)).toHaveLength(3);
  clock.advance(1);
  expect(outline()).toContain("L");
  expect(outline().match(/M/g)).toHaveLength(1 + holes);
  clock.advance(30);
  expect(outline().match(/M/g)).toHaveLength(3);
});

it("同造型实例使用独立蒙版，换色和父组件重绘不中断转头", async () => {
  const clock = frameClock();
  const { shape, tint } = defaultAppearance("a");
  const other = tints[2];
  const pair = (color: typeof tint) => <>
    <Portrait appearance={{ shape, tint: color }} size={36} mood="working" />
    <Portrait appearance={{ shape, tint }} size={36} mood="working" />
  </>;
  const { container, rerender } = render(pair(tint));
  await waitFor(() => expect(container.querySelectorAll(".avatar-art > svg")).toHaveLength(2));
  const [left, right] = container.querySelectorAll(".avatar-art > svg");
  expect(left.querySelector("mask")!.id).not.toBe(right.querySelector("mask")!.id);
  const reference = document.createElement("div");
  const driver = createAvatar(reference, {
    id: left.id, seed: shape.id, shape: shape.id, color: tint.color, size: 36, state: "working",
  });
  const first = left.querySelector("defs path")!.getAttribute("d");
  clock.advance(23);
  expect(left.querySelector("defs path")).not.toHaveAttribute("d", first);
  rerender(pair(tint));
  rerender(pair(other));
  driver.update({ appearance: paintOf(other.color) });
  clock.advance(15);
  expect(left.outerHTML).toBe(reference.innerHTML);
  expect(right.querySelector("use")).toHaveAttribute("fill", tint.color);
  expect(left.querySelector("use")).toHaveAttribute("fill", other.color);
  driver.destroy();
});

it("保存新造型后沿用成员的动作时钟，下一帧仍能继续播放", async () => {
  const clock = frameClock();
  const portrait = (shape: typeof shapes[number]) =>
    <Portrait seed="member" appearance={{ shape, tint: tints[0] }} size={36} mood="working" />;
  const { container, rerender } = render(portrait(shapes[0]));
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  const host = container.querySelector(".avatar-art")!;
  const paths = new Set<string>();
  for (const shape of shapes) {
    rerender(portrait(shape));
    clock.advance(2);
    expect(clock.pending.size).toBe(1);
    expect(host).toHaveAttribute("data-shape", shape.id);
    const path = host.querySelector("path")!.getAttribute("d")!;
    expect(path).toMatch(/^M/);
    paths.add(path);
  }
  expect(paths.size).toBe(shapes.length);
});

it("连续保存造型时从当前轮廓过渡到最后的选择，保留转头进度", async () => {
  const clock = frameClock();
  const portrait = (shape: typeof shapes[number]) =>
    <Portrait seed="member" appearance={{ shape, tint: tints[2] }} size={72} mood="working" />;
  const pair = (shape: typeof shapes[number]) => <>{portrait(shape)}{portrait(shapes[2])}</>;
  const { container, rerender } = render(pair(shapes[0]));
  await waitFor(() => expect(container.querySelectorAll(".avatar-art > svg")).toHaveLength(2));
  const [changing, target] = container.querySelectorAll(".avatar-art");
  const paths = (node: Element) => Array.from(node.querySelectorAll("path"), path => path.getAttribute("d"));
  clock.advance(12);
  const original = paths(changing);
  rerender(pair(shapes[1]));
  expect(paths(changing)).toEqual(original);
  clock.advance(8);
  const midway = paths(changing);
  expect(midway).not.toEqual(original);
  rerender(pair(shapes[2]));
  expect(paths(changing)).toEqual(midway);
  expect(paths(changing)).not.toEqual(paths(target));
  clock.advance(40);
  expect(paths(changing)).toEqual(paths(target));
});

it.each([
  { seed: "member-1", frame: 99, cutouts: 3 },
  { seed: "member-15", frame: 60, cutouts: 2 },
])("转头中换形时未配对的眼部轮廓在原位置收放，第 $frame 帧", async ({ seed, frame, cutouts }) => {
  const clock = frameClock();
  const portrait = (shape: typeof shapes[number]) =>
    <Portrait seed={seed} appearance={{ shape, tint: tints[2] }} size={72} mood="working" />;
  const { container, rerender } = render(portrait(shapes[3]));
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  clock.advance(frame - 12);
  rerender(portrait(shapes[4]));
  clock.advance(12);
  const eyes = container.querySelector(".avatar-art > svg mask path")!.getAttribute("d")!;
  expect(eyes).not.toMatch(/NaN|Infinity/);
  expect(eyes.match(/M/g)).toHaveLength(cutouts);
});

it("加载中切换动作时采用最新状态，运行时切换减少动效或历史展示会停止动画", async () => {
  const clock = frameClock();
  const reduce = motionPreference(false);
  const { container, rerender } = render(<Avatar id="a" mood="blocked" />);
  rerender(<Avatar id="a" mood="thinking" />);
  const host = container.querySelector(".avatar-art");
  const live = () => container.querySelector(".avatar-art > svg");
  await waitFor(() => expect(live()).toBeInTheDocument());
  clock.advance(24);
  expect(live()?.querySelectorAll("circle")).toHaveLength(2);
  expect(clock.pending.size).toBe(1);
  reduce(true);
  expect(container.querySelector(".avatar-art")).toBe(host);
  expect(live()).toBeNull();
  expect(clock.pending.size).toBe(0);
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(2);
  reduce(false);
  await waitFor(() => expect(live()).toBeInTheDocument());
  expect(container.querySelector(".avatar-art")).toBe(host);
  expect(host?.children).toHaveLength(1);
  rerender(<Avatar id="a" />);
  expect(live()).toBeNull();
  expect(clock.pending.size).toBe(0);
  expect(container.querySelector(".avatar-art")).not.toHaveAttribute("data-mood");
  expect(container.querySelectorAll("mask path[d]")).toHaveLength(2);
});

it("只在空闲头像内跟随指针，离开、触屏或切换动作时不跟随", async () => {
  const clock = frameClock();
  const { container, rerender } = render(<Avatar id="a" size={36} mood="idle" />);
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  const host = container.querySelector(".avatar-art")!;
  vi.spyOn(host, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 20, 36, 36));
  const reference = document.createElement("div");
  const driver = createAvatar(reference, {
    id: host.querySelector("svg")!.id, seed: "a", shape: "wedge", color: "blue", size: 36, state: "idle",
  });
  const check = () => {
    clock.advance(18);
    expect(host.innerHTML).toBe(reference.innerHTML);
  };
  const enter = (pointerType: string) => {
    fireEvent.pointerEnter(host, { pointerType });
    fireEvent.pointerMove(host, { pointerType, clientX: 37, clientY: 29 });
  };
  const follow = () => {
    enter("mouse");
    driver.update({ isFollowingPointer: true });
    driver.gaze(Object.assign([.125, .125], { x: .125, y: .125 }));
    check();
  };
  clock.advance(36);
  follow();
  fireEvent.pointerLeave(host);
  driver.update({ isFollowingPointer: false });
  fireEvent.pointerMove(window, { clientX: 100, clientY: 100 });
  check();
  enter("touch");
  check();
  follow();
  rerender(<Avatar id="a" size={36} mood="working" />);
  driver.update({ state: "working", isFollowingPointer: false });
  fireEvent.pointerMove(host, { clientX: 27, clientY: 33, pointerType: "mouse" });
  check();
  rerender(<Avatar id="a" size={36} mood="idle" />);
  fireEvent.pointerMove(host, { clientX: 19, clientY: 47, pointerType: "mouse" });
  driver.update({ state: "idle", isFollowingPointer: true });
  driver.gaze(Object.assign([-.125, -.125], { x: -.125, y: -.125 }));
  check();
  driver.destroy();
});

it("离开视口暂停，回到视口继续，卸载时释放跟随和观察器", async () => {
  const clock = frameClock();
  const disconnect = vi.fn();
  let visible: (value: boolean) => void;
  vi.stubGlobal("IntersectionObserver", class {
    constructor(change: (entries: { isIntersecting: boolean }[]) => void) {
      visible = value => change([{ isIntersecting: value }]);
    }
    observe = vi.fn();
    disconnect = disconnect;
  });
  const { container, unmount } = render(<Avatar id="a" mood="idle" />);
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  const host = container.querySelector(".avatar-art")!;
  const bounds = vi.spyOn(host, "getBoundingClientRect");
  visible!(false);
  expect(clock.pending.size).toBe(0);
  visible!(true);
  expect(clock.pending.size).toBe(1);
  fireEvent.pointerMove(host, { pointerType: "pen", clientX: 2, clientY: 4 });
  expect(bounds).toHaveBeenCalledOnce();
  unmount();
  fireEvent.pointerMove(window, { pointerType: "pen", clientX: 5, clientY: 7 });
  expect(bounds).toHaveBeenCalledOnce();
  expect(disconnect).toHaveBeenCalledOnce();
  expect(clock.pending.size).toBe(0);
});

it("资料卡尺寸下，眨眼、跟随和工作转回复的双眼位置符合实录", async () => {
  const clock = frameClock();
  const appearance = { shape: shapes[0], tint: tints[2] };
  const portrait = (mood: AvatarMood) =>
    <Portrait appearance={appearance} seed="motion-_r_1_" size={72} mood={mood} />;
  const { container, rerender } = render(portrait("idle"));
  const host = container.querySelector(".avatar-art")!;
  await waitFor(() => expect(host.querySelector(":scope > svg path")).toBeInTheDocument());
  vi.spyOn(host, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 72, 72));

  function eyeBounds() {
    const path = host.querySelector(":scope > svg path")!.getAttribute("d")!;
    return path.split("M").slice(2).map(eye => {
      const points = eye.replace(/Z$/, "").split("L").map(pair => pair.split(" ").map(Number));
      const xs = points.map(([x]) => x);
      const ys = points.map(([, y]) => y);
      const x = (Math.min(...xs) + Math.max(...xs)) / 2;
      const y = (Math.min(...ys) + Math.max(...ys)) / 2;
      return [x, y, Math.max(...ys) - Math.min(...ys)].map(value => Number(value.toFixed(3)));
    });
  }

  const samples = new Map([
    [27, [[25.88, 35.61, 12.94], [39.95, 36.22, 12.94]]],
    [35, [[25.63, 35.58, 2.66], [39.86, 36.23, 2.68]]],
    [60, [[26.895, 36.285, 12.95], [41.07, 36.74, 12.94]]],
    [84, [[30.265, 36.69, 12.88], [44.42, 36.305, 12.89]]],
    [132, [[29.39, 36.03, 12.22], [42.905, 36.02, 12.22]]],
    [218, [[38.155, 28.995, 10.53], [48.1, 24.34, 9.9]]],
    [269, [[20.855, 34.535, 12.11], [33.685, 34.29, 12.1]]],
    [270, [[20.94, 34.54, 12.2], [33.805, 34.27, 12.2]]],
    [311, [[29.495, 41.07, 17.78], [43.745, 41.375, 17.75]]],
  ]);
  for (let frame = 0; frame <= 311; frame++) {
    if (frame === 36) fireEvent.pointerEnter(host, { pointerType: "mouse" });
    if (frame >= 36 && frame < 132) {
      const angle = (frame - 36) * Math.PI / 48;
      const clientX = 36 + Math.round(29 * Math.cos(angle) * 8) / 8;
      const clientY = 36 + Math.round(26 * Math.sin(angle) * 8) / 8;
      fireEvent.pointerMove(host, { pointerType: "mouse", clientX, clientY });
    }
    if (frame === 132) fireEvent.pointerLeave(host);
    if (frame === 180) rerender(portrait("working"));
    if (frame === 270) rerender(portrait("responding"));
    clock.advance(1);
    const expected = samples.get(frame);
    if (expected) expect(eyeBounds(), `第 ${frame} 帧的眼睛中心和高度`).toEqual(expected);
  }
});

it("顶栏头像组让同一成员优先在名单中播放，聚焦头像组时切回顶栏", async () => {
  motionPreference(false);
  frameClock();
  const { container, getByRole } = render(<MemberIdentities members={[]}>
    <button type="button" aria-label="频道成员"><AvatarGroup people={[{ id: "a", mood: "working" }]} /></button>
    <div className="member-row"><Avatar id="a" mood="working" /></div>
  </MemberIdentities>);
  const group = getByRole("button", { name: "频道成员" });
  const playing = () => Array.from(container.querySelectorAll(".avatar-art"), el => !!el.querySelector(":scope > svg"));
  await waitFor(() => expect(playing()).toEqual([false, true]));
  act(() => group.focus());
  await waitFor(() => expect(playing()).toEqual([true, false]));
  act(() => group.blur());
  await waitFor(() => expect(playing()).toEqual([false, true]));
});

it("同一身份在当前操作位置播放，其他位置保留姿态，历史不参与", async () => {
  const reduce = motionPreference(false);
  const clock = frameClock();
  const scene = (card: boolean) => <StrictMode><MemberIdentities members={[]}>
    <div className="member-row"><button><Avatar id="a" mood="thinking" /></button></div>
    <div className="live-progress"><Avatar id="a" mood="working" /></div>
    <div className="live-progress"><Avatar id="b" mood="waiting" /></div>
    <div className="message"><Avatar id="a" /></div>
    {card && <div className="member-work"><Avatar id="a" mood="thinking" /></div>}
  </MemberIdentities></StrictMode>;
  const { container, rerender, unmount } = render(scene(false));
  const row = container.querySelector(".member-row")!;
  const playing = () => Array.from(container.querySelectorAll(".avatar-art"), el => !!el.querySelector(":scope > svg"));
  await waitFor(() => expect(playing()).toEqual([false, true, true, false]));
  expect(row.querySelectorAll(".avatar-symbol circle")).toHaveLength(2);
  fireEvent.pointerEnter(row, { pointerType: "mouse" });
  await waitFor(() => expect(playing()).toEqual([true, false, true, false]));
  expect(container.querySelector(".live-progress [data-mood=working] .avatar-figure")).toBeInTheDocument();
  rerender(scene(true));
  await waitFor(() => expect(playing()).toEqual([false, false, true, false, true]));
  fireEvent.pointerLeave(row);
  rerender(scene(false));
  await waitFor(() => expect(playing()).toEqual([false, true, true, false]));
  act(() => row.querySelector("button")!.focus());
  await waitFor(() => expect(playing()).toEqual([true, false, true, false]));
  reduce(true);
  expect(playing()).toEqual([false, false, false, false]);
  expect(clock.pending.size).toBe(0);
  reduce(false);
  await waitFor(() => expect(playing()).toEqual([true, false, true, false]));
  unmount();
  expect(clock.pending.size).toBe(0);
});

it("离屏让出播放，移除后不再影响同名标识的另一工作区", async () => {
  motionPreference(false);
  const entries = new Map<Element, Set<IntersectionObserverCallback>>();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(private callback: IntersectionObserverCallback) {}
    observe(node: Element) {
      const calls = entries.get(node) ?? new Set();
      calls.add(this.callback);
      entries.set(node, calls);
    }
    disconnect() {
      for (const calls of entries.values()) calls.delete(this.callback);
    }
  });
  const { container, unmount } = render(<>
    <MemberIdentities members={[]}>
      <div className="live-progress"><Avatar id="a" mood="working" /></div>
      <div className="member-row"><Avatar id="a" mood="working" /></div>
    </MemberIdentities>
    <MemberIdentities members={[]}><Avatar id="a" mood="working" /></MemberIdentities>
  </>);
  const nodes = Array.from(container.querySelectorAll(".avatar-art"));
  const playing = () => nodes.map(el => !!el.querySelector(":scope > svg"));
  const visible = (isIntersecting: boolean) => act(() => {
    for (const callback of [...entries.get(nodes[0])!]) {
      callback([{ isIntersecting } as IntersectionObserverEntry], {} as IntersectionObserver);
    }
  });
  await waitFor(() => expect(playing()).toEqual([true, false, true]));
  visible(false);
  await waitFor(() => expect(playing()).toEqual([false, true, true]));
  visible(true);
  await waitFor(() => expect(playing()).toEqual([true, false, true]));
  unmount();
  expect([...entries.values()].every(calls => calls.size === 0)).toBe(true);
});

it("带初始悬停坐标挂载时立即朝向指针，离开后停止跟随", async () => {
  const clock = frameClock();
  const { container } = render(<Avatar id="a" size={36} mood="idle" pointer={{ x: 37, y: 29 }} />);
  const host = container.querySelector(".avatar-art")!;
  vi.spyOn(host, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 20, 36, 36));
  await waitFor(() => expect(container.querySelector(".avatar-art > svg")).toBeInTheDocument());
  const reference = document.createElement("div");
  const driver = createAvatar(reference, {
    id: host.querySelector("svg")!.id, seed: "a", shape: "wedge", color: "blue", size: 36, state: "idle",
  });
  driver.update({ isFollowingPointer: true });
  driver.gaze(Object.assign([.125, .125], { x: .125, y: .125 }));
  clock.advance(18);
  expect(host.innerHTML).toBe(reference.innerHTML);

  fireEvent.pointerLeave(host);
  driver.update({ isFollowingPointer: false });
  fireEvent.pointerMove(window, { clientX: 100, clientY: 100 });
  clock.advance(18);
  expect(host.innerHTML).toBe(reference.innerHTML);
  driver.destroy();
});

it("once 模式仅在进入时播放短暂对应动作，平滑回到静止姿态后停止帧循环且悬停不重播", async () => {
  const clock = frameClock();
  const { container, rerender } = render(
    <MemberIdentities members={[]}>
      <Avatar id="a" size={32} mood="blocked" once="t1" />
    </MemberIdentities>,
  );
  const host = container.querySelector(".avatar-art")!;
  await waitFor(() => expect(host.querySelector(":scope > svg")).toBeInTheDocument());
  expect(host).toHaveAttribute("data-mood", "blocked");
  expect(clock.pending.size).toBe(1);

  act(() => { clock.advance(160); });
  await waitFor(() => expect(host.querySelector(":scope > svg")).toBeNull());
  expect(host).not.toHaveAttribute("data-mood");
  expect(host.querySelector(".avatar-figure")).toBeInTheDocument();
  expect(clock.pending.size).toBe(0);

  fireEvent.pointerEnter(host, { pointerType: "mouse" });
  rerender(
    <MemberIdentities members={[]}>
      <Avatar id="a" size={32} mood="blocked" once="t1" />
    </MemberIdentities>,
  );
  expect(host.querySelector(":scope > svg")).toBeNull();
  expect(clock.pending.size).toBe(0);

  rerender(
    <MemberIdentities members={[]}>
      <Avatar id="a" size={32} mood="waiting" once="t2" />
    </MemberIdentities>,
  );
  await waitFor(() => expect(host.querySelector(":scope > svg")).toBeInTheDocument());
  expect(host).toHaveAttribute("data-mood", "waiting");
  act(() => { clock.advance(200); });
  await waitFor(() => expect(host.querySelector(":scope > svg")).toBeNull());
  expect(host).not.toHaveAttribute("data-mood");
  expect(clock.pending.size).toBe(0);
});
