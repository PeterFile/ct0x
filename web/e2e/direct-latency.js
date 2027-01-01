async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  const bot = page.locator("#project-list").getByRole("button", { name: /^(林星|私聊助手)$/ });
  await bot.click();
  const installed = (await bot.innerText()).includes("私聊助手");
  const turns = installed ? 3 : 5;
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  await composer.evaluate(node => {
    node.addEventListener("keydown", event => {
      if (event.key === "Enter" && event.isTrusted) window.sent = performance.timeOrigin + performance.now();
    }, true);
    window.samples = [];
    new MutationObserver(() => {
      for (const text of document.querySelectorAll(".live-run .chat-markdown p:not([elementtiming])")) {
        text.setAttribute("elementtiming", text.closest("article").dataset.turn);
      }
    }).observe(document, { subtree: true, childList: true });
    new PerformanceObserver(list => {
      for (const { identifier, element, renderTime, intersectionRect } of list.getEntries()) {
        const match = element?.textContent.match(/^第(\d+)行日期正确 (\d+)。$/) ?? element?.textContent.match(/^direct-reply-(\d+)。$/);
        if (!match || !identifier || !renderTime || !intersectionRect.width || !intersectionRect.height || document.hidden) continue;
        const rect = element.getBoundingClientRect();
        if (!element.contains(document.elementFromPoint(rect.left + 5, rect.top + rect.height / 2))) continue;
        const painted = performance.timeOrigin + renderTime;
        window.samples.push({ round: Number(match[1]), turn: identifier, sentMS: window.sent, sendMS: painted - window.sent, emitMS: match[2] ? painted - Number(match[2]) : undefined });
      }
    }).observe({ type: "element" });
  });
  for (let round = 1; round <= turns; round++) {
    const message = installed ? "direct-input-" + round : "核对报表第" + round + "行";
    await composer.fill(message);
    const [sent] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/messages")),
      composer.press("Enter"),
    ]);
    if (!sent.ok() || (await sent.json()).message.content !== message) throw Error("发送消息失败");
    await page.locator("article[data-message]").getByText(installed ? "direct-reply-" + round + "。" : "已确认第" + round + "行。", { exact: true }).waitFor();
    const sample = await page.evaluate(() => window.samples.at(-1));
    if (sample?.round !== round || !(sample.sendMS > 0) || !installed && !(sample.sendMS > sample.emitMS && sample.emitMS >= 0)) throw Error("未绘制本轮首段正文 " + JSON.stringify(sample));
  }
  const samples = await page.evaluate(() => window.samples);
  if (samples.length !== turns || new Set(samples.map(s => s.turn)).size !== turns) throw Error("私聊轮次重复");
  return { result: "direct-latency-e2e passed", samples };
}
