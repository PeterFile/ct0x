async source => {
  const browser = source.context().browser();
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  const button = name => page.getByRole("button", { name, exact: true });
  const dialog = page.getByRole("dialog", { name: "收件箱" });
  const question = "是否纳入周末样本？";
  const unread = "/api/v1/me/inbox";
  const pending = "/api/v1/me/pending-decisions";
  const samples = [];
  const errors = [];
  const requests = [];
  const cancelled = [];
  const endpoint = path => path.endsWith("/inbox") && path !== unread ? "channel-inbox" : path.split("/").pop();
  try {
    await page.goto(source.url());
    await button("项目").click();
    const settlement = button("结算团队");
    if (await settlement.getAttribute("aria-expanded") === "false") await settlement.click();
    const group = page.locator("#project-list").getByRole("region", { name: "结算团队", exact: true });
    await group.getByRole("button", { name: "验收", exact: true }).click();
    await page.getByText(question, { exact: true }).waitFor();
    await page.addInitScript(() => {
      const sample = window.inboxTiming = { opens: [] };
      const now = () => performance.now();
      document.addEventListener("click", event => {
        if (event.target.closest("button")?.textContent === "在收件箱查看问题") sample.opens.at(-1).decisionClick = now();
        if (!event.target.closest('[data-route="inbox"]')) return;
        performance.mark("inbox-click");
        sample.opens.push({ click: now() });
      }, true);
      new MutationObserver(() => {
        const trigger = document.querySelector('[data-route="inbox"]');
        if (!trigger) return;
        sample.trigger ??= now();
        if (trigger.querySelector('[aria-label="未读消息：11"]')) sample.unread ??= now();
        if (trigger.querySelector('[aria-label="待我处理：12"]')) sample.pending ??= now();
        const open = sample.opens.at(-1);
        const panel = document.querySelector('dialog[open][aria-label="收件箱"]');
        if (!open || !panel) return;
        open.dialog ??= now();
        const tab = panel.querySelector('[role="tab"][aria-selected="true"]')?.getAttribute("aria-label");
        open.tab ??= tab;
        if (sample.pending) open.tabAfterPending ??= tab;
        if (panel.querySelector(".decision-form textarea:enabled:not([readonly])")) open.answerReady ??= now();
        if (open.rows) return;
        const rows = panel.querySelectorAll(".inbox-expand:enabled");
        if (rows.length !== (tab === "未读消息" ? 11 : 12)) return;
        open.rows = now();
        requestAnimationFrame(() => {
          const { x, y, width, height } = rows[0].getBoundingClientRect();
          open.hit = rows[0].contains(document.elementFromPoint(x + width / 2, y + height / 2));
          open.frame = now();
          requestAnimationFrame(() => {
            open.next = now();
            open.clickToNextFrameMs = open.next - open.click;
          });
        });
      }).observe(document, { childList: true, subtree: true });
    });
    page.on("pageerror", error => errors.push(error.message));
    page.on("request", req => {
      const path = new URL(req.url()).pathname;
      if (path.startsWith("/api/")) requests.push(endpoint(path));
    });
    page.on("response", res => {
      if (res.status() >= 400) errors.push(endpoint(new URL(res.url()).pathname) + " " + res.status());
    });
    page.on("requestfailed", req => {
      const name = endpoint(new URL(req.url()).pathname);
      const failure = name + " " + req.failure().errorText;
      if (failure === "messages net::ERR_ABORTED") cancelled.push(failure);
      else if (name !== "events") errors.push(failure);
    });

    for (let round = 0; round < 5; round++) for (const held of [[], [unread], [unread, pending], [pending]]) {
      requests.length = 0;
      cancelled.length = 0;
      let release;
      const gate = new Promise(resolve => { release = resolve; });
      const summaries = url => url.pathname === unread || url.pathname === pending;
      await page.route(summaries, async route => {
        if (held.includes(new URL(route.request().url()).pathname)) await gate;
        await route.continue();
      });
      await page.reload();
      await page.getByText(question, { exact: true }).waitFor();
      if (!held.includes(pending)) await page.waitForFunction(() => window.inboxTiming.pending);
      if (!held.includes(unread)) await page.waitForFunction(() => window.inboxTiming.unread);
      const pendingOnly = held.includes(pending) && !held.includes(unread);
      for (let i = 0; i < 2; i++) {
        await button("收件箱").click();
        const reading = i === 0 && pendingOnly;
        const unreadTab = dialog.getByRole("tab", { name: "未读消息", selected: true });
        if (reading) {
          await page.waitForFunction(() => window.inboxTiming.opens[0]?.next);
          await unreadTab.waitFor();
          await button("支付团队 / 日常").click();
          await dialog.getByText(question, { exact: true }).waitFor();
        }
        if (i === 0 && held.length) {
          await page.waitForFunction(() => performance.now() >= window.inboxTiming.opens[0].click + 120);
          await page.evaluate(() => { window.inboxTiming.release = performance.now(); });
          release();
        }
        if (reading) {
          await page.waitForFunction(() => window.inboxTiming.pending);
          await unreadTab.waitFor();
          await dialog.getByRole("button", { name: "在收件箱查看问题", exact: true }).click();
        } else await page.waitForFunction(index => window.inboxTiming.opens[index]?.next, i);
        await dialog.getByRole("tab", { name: "待我处理", selected: true }).waitFor();
        for (const project of ["支付团队", "结算团队"]) {
          const section = dialog.getByRole("region", { name: project, exact: true });
          if (await section.locator('.inbox-expand[aria-description="1 项"]').count() !== 6) throw Error("项目待决数量错误");
          await button(project + " / 日常").waitFor();
        }
        if (!reading) await button("支付团队 / 日常").click();
        await dialog.getByText(question, { exact: true }).waitFor();
        if (!await dialog.getByRole("textbox", { name: "答复" }).isEditable()) throw Error("待决项无法答复");
        await page.keyboard.press("Escape");
        await dialog.waitFor({ state: "detached" });
      }
      await page.waitForFunction(() => window.inboxTiming.unread && window.inboxTiming.pending);
      await page.unroute(summaries);
      const sample = await page.evaluate(() => ({
        ...window.inboxTiming,
        resources: performance.getEntriesByType("resource").filter(entry => new URL(entry.name).pathname.startsWith("/api/"))
          .map(entry => ({ name: new URL(entry.name).pathname, status: entry.responseStatus, start: entry.startTime, end: entry.responseEnd })),
      }));
      for (const row of sample.resources) row.name = endpoint(row.name);
      const click = sample.opens[0].click;
      for (const url of [unread, pending]) {
        const rows = sample.resources.filter(row => row.name === url.split("/").pop());
        if (rows.length !== 1 || rows[0].start > click || (rows[0].end > click) !== held.includes(url)) throw Error("摘要请求状态与场景不符");
      }
      if (!sample.resources.some(row => row.name === "messages" && row.status === 200)) throw Error("消息时间线未成功加载");
      if (sample.opens.length !== 2 || !sample.opens.every(open => open.hit)) throw Error("首行无法点击");
      if (pendingOnly) {
        const [first, reopened] = sample.opens;
        if (first.tab !== "未读消息" || first.tabAfterPending !== "未读消息" || reopened.tab !== "待我处理") throw Error("待决加载前后的收件箱分类错误");
        if (!(first.next <= sample.pending && sample.pending <= first.decisionClick && first.decisionClick <= first.answerReady)) throw Error("未能区分未读列表和待决答复的就绪时间");
      }
      if (errors.length) throw Error(JSON.stringify(errors));
      samples.push({ round, held, ...sample, requests: requests.slice(), cancelled: cancelled.slice() });
    }
    return { browser: browser.version(), samples };
  } finally {
    await page.close();
  }
}
