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
  const endpoint = request => new URL(request.url()).pathname.split("/").pop();
  try {
    await page.goto(source.url());
    await button("支付团队").click();
    await button("日常").click();
    await page.getByText(question, { exact: true }).waitFor();
    await page.addInitScript(() => {
      const sample = window.inboxTiming = { opens: [] };
      const now = () => performance.now();
      document.addEventListener("click", event => {
        if (!event.target.closest('[data-route="inbox"]')) return;
        performance.mark("inbox-click");
        sample.opens.push({ click: now() });
      }, true);
      new MutationObserver(() => {
        const trigger = document.querySelector('[data-route="inbox"]');
        if (!trigger) return;
        sample.trigger ??= now();
        if (trigger.querySelector('[aria-label="未读消息：12"]')) sample.unread ??= now();
        if (trigger.querySelector('[aria-label="待我处理：12"]')) sample.pending ??= now();
        const open = sample.opens.at(-1);
        const panel = document.querySelector('dialog[open][aria-label="收件箱"]');
        if (!open || open.rows || !panel) return;
        open.dialog ??= now();
        const rows = panel.querySelectorAll(".inbox-expand:enabled");
        if (rows.length !== 12) return;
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
      if (new URL(req.url()).pathname.startsWith("/api/")) requests.push(endpoint(req));
    });
    page.on("response", res => {
      if (res.status() >= 400) errors.push(endpoint(res) + " " + res.status());
    });
    page.on("requestfailed", req => {
      const failure = endpoint(req) + " " + req.failure().errorText;
      if (failure === "messages net::ERR_ABORTED") cancelled.push(failure);
      else if (endpoint(req) !== "events") errors.push(failure);
    });

    for (let round = 0; round < 5; round++) for (const held of [[], [unread], [unread, pending]]) {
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
      for (let i = 0; i < 2; i++) {
        await button("收件箱").click();
        if (i === 0 && held.length) {
          await page.waitForFunction(() => performance.now() >= window.inboxTiming.opens[0].click + 120);
          await page.evaluate(() => { window.inboxTiming.release = performance.now(); });
          release();
        }
        await page.waitForFunction(index => window.inboxTiming.opens[index]?.next, i);
        await dialog.getByRole("button", { name: "待我处理", pressed: true }).waitFor();
        for (const project of ["支付团队", "结算团队"]) {
          const section = dialog.getByRole("region", { name: project, exact: true });
          if (await section.locator('.inbox-expand[aria-description="1 项"]').count() !== 6) throw Error("项目待决数量错误");
          await button(project + " / 日常").waitFor();
        }
        await button("支付团队 / 日常").click();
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
          .map(entry => ({ name: new URL(entry.name).pathname.split("/").pop(), status: entry.responseStatus, start: entry.startTime, end: entry.responseEnd })),
      }));
      const click = sample.opens[0].click;
      for (const url of [unread, pending]) {
        const rows = sample.resources.filter(row => row.name === url.split("/").pop());
        if (rows.length !== 1 || rows[0].start > click || (rows[0].end > click) !== held.includes(url)) throw Error("摘要请求状态与场景不符");
      }
      if (!sample.resources.some(row => row.name === "messages" && row.status === 200)) throw Error("消息时间线未成功加载");
      if (sample.opens.length !== 2 || !sample.opens.every(open => open.hit)) throw Error("首行无法点击");
      if (errors.length) throw Error(JSON.stringify(errors));
      samples.push({ round, held, ...sample, requests: requests.slice(), cancelled: cancelled.slice() });
    }
    return { browser: browser.version(), samples };
  } finally {
    await page.close();
  }
}
