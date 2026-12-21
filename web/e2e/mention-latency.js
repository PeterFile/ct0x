async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await page.addInitScript(() => {
    window.firstText = new Map();
    window.EventSource = class extends EventSource {
      constructor(...args) {
        super(...args);
        this.addEventListener("open", () => {
          if (new URL(this.url).searchParams.get("activity_channel_id")) window.connected = true;
        });
        this.addEventListener("activity", event => {
          const at = performance.now();
          const { turn_id, text } = JSON.parse(event.data);
          if (text === "我是codex" && !window.firstText.has(turn_id)) window.firstText.set(turn_id, at);
        });
        this.addEventListener("message", event => {
          const { type, entity_id } = JSON.parse(event.data);
          if (type === "message" && entity_id && !window.firstText.has(entity_id)) window.firstText.set(entity_id, performance.now());
        });
      }
    };
  });
  await page.reload();
  await button("测试").click();
  await button("群").click();
  await page.waitForFunction(() => window.connected);
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const replies = timeline.locator("article[data-message] .chat-markdown p").filter({ hasText: "我是codex" });
  await timeline.evaluate(root => {
    if (!PerformanceObserver.supportedEntryTypes.includes("element")) throw new Error("浏览器不支持元素绘制计时");
    new MutationObserver(() => {
      const source = window.relay ? "data-message" : "data-turn";
      for (const text of root.querySelectorAll(`article[${source}] .chat-markdown p:not([elementtiming])`)) {
        if (text.textContent !== "我是codex") continue;
        const id = text.closest("article").getAttribute(source);
        if (!window.relay || window.firstText.get(id) > window.sent) text.setAttribute("elementtiming", id);
      }
    }).observe(root, { subtree: true, childList: true, characterData: true });
    new PerformanceObserver(list => {
      for (const entry of list.getEntries()) {
        const { identifier, element, renderTime, intersectionRect } = entry;
        if (!identifier || !element || !window.sent || renderTime <= window.sent || document.hidden ||
          !intersectionRect.width || !intersectionRect.height || element.textContent !== "我是codex") continue;
        const box = element.getBoundingClientRect();
        if (!element.contains(document.elementFromPoint(box.left + intersectionRect.width / 2, box.top + box.height / 2))) continue;
        window.reply ??= {
          [window.relay ? "reply" : "turn"]: identifier,
          sentMS: performance.timeOrigin + window.sent,
          eventMS: performance.timeOrigin + window.firstText.get(identifier),
          visibleMS: performance.timeOrigin + renderTime,
        };
      }
    }).observe({ type: "element" });
  });

  async function send(name, body) {
    if (name) {
      await input.fill("@" + name);
      await button(name + " · 协作").click();
    }
    await input.fill(body);
    await page.waitForFunction(() => document.querySelector(".composer-send:enabled"));
    await input.evaluate(node => {
      window.sent = undefined;
      window.reply = null;
      node.addEventListener("keydown", event => {
        if (event.key === "Enter" && event.isTrusted) window.sent = performance.now();
      }, { once: true, capture: true });
    });
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/messages")),
      input.press("Enter"),
    ]);
    if (!response.ok()) throw new Error("发送失败 " + response.status());
    const { message } = await response.json();
    if (message.content !== body || (message.recipient_member_ids?.length ?? 0) !== (name ? 1 : 0)) throw new Error("发送内容或收件人数不符");
    return message.id;
  }

  async function sample(name, body, index) {
    const message = await send(name, body);
    await page.waitForFunction(() => window.reply);
    const status = await page.evaluate(async message => {
      const response = await fetch("/__fixture/visible", { method: "POST", body: JSON.stringify({ message, ...window.reply }) });
      return response.status;
    }, message);
    if (status !== 204) throw new Error("绘制确认失败 " + status);
    await replies.nth(index).waitFor();
    await timeline.locator("article[data-turn]").first().waitFor({ state: "hidden" });
    if (await replies.count() !== index + 1) throw new Error("目标回复重复");
  }

  await sample("codex", "@codex 请你介绍自己", 0);
  await sample("", "让 codex 自己介绍一下", 1);
  const original = timeline.locator("article[data-message]").filter({ hasText: "我是codex" }).first();
  await original.hover();
  await original.getByRole("button", { name: "回复", exact: true }).click();
  await sample("codex", "@codex 能再介绍一次吗", 2);
  await page.evaluate(() => { window.relay = true; });
  await sample("", "请管理员转问 codex，让他介绍一下自己", 3);
  await timeline.getByText("请你自己回答", { exact: true }).waitFor();
  await send("离线成员", "@离线成员 请你介绍自己");
  await timeline.getByText("指定成员不可用，本次未安排。", { exact: true }).waitFor();
  await button("重新安排").waitFor();
  await page.screenshot({ path: "mention-latency.png" });
  return "mention-latency-e2e passed";
}
