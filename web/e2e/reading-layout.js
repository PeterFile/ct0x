async page => {
  const left = page.locator("#channel-chat");
  const right = page.locator("#subarea-split");
  const handle = pane => page.locator('.pane-divider[data-pane="' + pane + '"]');
  const resize = async width => {
    await page.setViewportSize({ width, height: 900 });
    await right.waitFor({ state: width < 704 ? "detached" : "visible" });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  };
  const results = [];
  await right.waitFor();
  await page.locator("#channel-context").waitFor();
  const prefs = () => page.evaluate(() => ["subarea", "context"].map(key => localStorage.getItem("aw:v1:pane-width:" + key)));
  for (const pane of ["subarea", "context"]) {
    const divider = handle(pane);
    const column = page.locator("#" + (pane === "subarea" ? "subarea-split" : "channel-context"));
    const initial = (await column.boundingBox()).width;
    await divider.press("ArrowLeft");
    if (Math.abs((await column.boundingBox()).width - initial - 16) > 1) throw Error("键盘调宽步长异常");
  }
  const saved = await prefs();
  if (!saved[0] || !saved[1]) throw Error("调宽未保存");
  const draft = root => root.locator(".composer-line textarea");
  await draft(left).fill("频道阅读点和主草稿");
  await draft(right).fill("子区草稿");
  for (const width of [1440, 1376, 1375, 1200, 1120, 1119, 1024, 1023, 900, 896, 895, 704, 703, 390, 1440]) {
    await resize(width);
    const state = await page.evaluate(() => {
      const box = selector => document.querySelector(selector)?.getBoundingClientRect();
      const headers = [".sidebar-header", ".im-chat-header", ".im-subarea-split-header", "#channel-context .ops-header"]
        .map(box).filter(r => r?.width).map(r => [r.top, r.bottom, r.height]);
      const columns = [...document.querySelectorAll(".discussion-feed")].flatMap(el => {
        const stream = el.querySelector(".message-stream");
        const composer = el.querySelector(".discussion-composer");
        if (!stream?.offsetWidth || !composer?.offsetWidth) return [];
        const s = stream.getBoundingClientRect();
        const c = composer.getBoundingClientRect();
        const channel = !!el.closest("#channel-chat") && !!document.querySelector("#subarea-split");
        const delta = Math.max(Math.abs(s.x - c.x), Math.abs(s.right - c.right));
        return [{ channel, delta, width: s.width, size: getComputedStyle(stream).fontSize }];
      });
      const a = box("#channel-chat");
      const b = box("#subarea-split");
      const gap = b?.width ? Math.max(b.x - a.right, b.y - a.bottom) : null;
      return { headers, columns, gap, overflow: document.documentElement.scrollWidth - innerWidth };
    });
    results.push({ width, ...state });
    if (state.overflow > 0 || state.headers.some(([, , height]) => height !== 44) ||
      state.gap !== null && Math.abs(state.gap - 8) > 1 ||
      state.columns.some(c => c.delta > 1 || c.width > (c.channel ? 1016 : 784) || c.size !== (c.channel ? "16px" : "15px"))) throw Error(JSON.stringify(results.at(-1)));
    if (width >= 1024 && new Set(state.headers.map(([, bottom]) => bottom)).size > 1) throw Error("多栏头部未对齐");
    if (width >= 704 && (state.columns.length !== 2 || state.gap === null)) throw Error("独立讨论区未恢复");
  }
  if (JSON.stringify(saved) !== JSON.stringify(await prefs())) throw Error("临时约束覆盖分栏宽度");
  if (await draft(left).inputValue() !== "频道阅读点和主草稿" || await draft(right).inputValue() !== "子区草稿") throw Error("草稿未恢复");
  await handle("context").press("Enter");
  const reset = await prefs();
  if (reset[0] !== saved[0] || reset[1]) throw Error("复位影响另一栏");
  await page.emulateMedia({ reducedMotion: "reduce", forcedColors: "active" });
  await handle("subarea").press("ArrowRight");
  const focus = await handle("subarea").evaluate(node => getComputedStyle(node).outlineStyle);
  if (focus === "none") throw Error("强制颜色下焦点不可辨");
  const motion = await page.locator(".message").first().evaluate(el => ({
    reduced: matchMedia("(prefers-reduced-motion: reduce)").matches,
    duration: getComputedStyle(el).transitionDuration,
  }));
  if (!motion.reduced || motion.duration.split(",").some(t => parseFloat(t) !== 0)) throw Error("减少动态效果未生效");
  return { saved, reset, results, focus, motion };
}
