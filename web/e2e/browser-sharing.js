async page => {
  page.setDefaultTimeout(15000);
  let memoryRequests = 0;
  let teamRequests = 0;
  let inGroup = false;
  let groupRequests = 0;
  page.on("request", request => {
    if (new URL(request.url()).pathname.includes("/team-plans/")) teamRequests++;
    if (inGroup && /\/(browser-device|browser-messages)$/.test(new URL(request.url()).pathname)) groupRequests++;
    if (/\/memory\/(preview|actions)$/.test(new URL(request.url()).pathname)) memoryRequests++;
  });
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const size = width => page.setViewportSize({ width, height: 900 });
  const settings = async () => {
    await button("工作区设置").click();
    await button("通用设置", page.getByRole("navigation", { name: "工作区导航" })).click();
    await page.getByRole("region", { name: "专用浏览器" }).waitFor();
  };
  const capture = async (name, target) => {
    await target.scrollIntoViewIfNeeded();
    const overflow = await target.evaluate(el => {
      const box = el.getBoundingClientRect();
      const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
      return document.documentElement.scrollWidth > innerWidth || !el.contains(hit) || box.left < 0 || box.right > innerWidth;
    });
    if (overflow) throw Error("操作被遮挡或超出窗口");
    await page.screenshot({ path: name + ".png", animations: "disabled" });
  };
  await size(1440);
  await settings();
  await button("启动浏览器").click();
  await button("撤销待发送授权").click();
  await page.getByText(/已撤销待发送的分享/).waitFor();
  await capture("browser-settings", button("停止浏览器"));
  await button("返回工作区").click();
  for (const name of ["甲", "乙"]) {
    const sidebar = page.locator("#project-list");
    await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
    const bot = button(name, sidebar);
    if (name === "乙" && !(await bot.getAttribute("aria-description"))?.includes("主 Bot")) throw Error("主 Bot 标识丢失");
    await bot.click();
    await page.getByRole("heading", { name: name + "的私聊", exact: true }).waitFor();
    if (name === "乙") await size(390);
    const composer = page.getByRole("textbox", { name: "消息", exact: true });
    await composer.fill(name + "的草稿");
    await button("分享网页").click();
    const panel = page.getByRole("dialog", { name: "分享网页选区" });
    await panel.getByText(/controlled-model/).waitFor();
    await panel.getByRole("textbox").fill(name === "甲" ? "请记住并保密：甲的请求" : "乙的请求");
    const request = button("发起主机确认", panel);
    await capture(name === "甲" ? "share-desktop" : "share-mobile", request);
    await request.click();
    await panel.waitFor({ state: "detached" });
    await page.locator(".message-history").getByText(name === "甲" ? "已读[本轮网页选区]" : "收到更新", { exact: true }).first().waitFor();
    if (await composer.inputValue() !== name + "的草稿") throw Error("网页分享修改了普通私聊草稿");
    if (memoryRequests || await page.getByRole("region", { name: "私聊记忆" }).count()) throw Error("网页分享触发了记忆指令");
    if (await page.getByText(/网页夹具标记/).count()) throw Error("选区原文泄露");
    if (name === "乙" && await page.getByText(/甲的请求/).count()) throw Error("跨私聊显示了消息");
    if (name === "乙") {
      await button("分享网页").click();
      await panel.getByText(/controlled-model/).waitFor();
      await panel.getByRole("textbox").fill("帮我创建两个 Bot，一个做市场调研，一个负责文案");
      await request.click();
      await panel.waitFor({ state: "detached" });
      await page.locator(".message-history").getByText(/分成调研与撰写两项工作/).first().waitFor();
      if (teamRequests || await page.getByRole("region", { name: "Bot 团队方案" }).count()) throw Error("网页回答触发了组队方案");
      if (memoryRequests || await composer.inputValue() !== "乙的草稿") throw Error("网页回答修改了普通草稿或触发了记忆指令");
      await capture("share-inert-team", composer);
    }
    if (name === "甲") {
      await button("会话", page.getByRole("group", { name: "会话导航" })).click();
      await button("选区隔离群", sidebar).click();
      await page.getByRole("heading", { name: "选区隔离群", exact: true }).first().waitFor();
      inGroup = true;
      const timeline = page.getByRole("region", { name: "消息时间线" });
      const notices = timeline.getByRole("article").filter({ hasText: "加入了群聊" });
      await notices.nth(1).waitFor();
      for (const width of [390, 1440]) {
        await size(width);
        await capture("group-boundary-" + width, composer);
        if (await button("分享网页").count() || groupRequests) throw Error("群聊借用了个人浏览器");
        if (await notices.count() !== 2 || await notices.filter({ hasText: "甲 加入了群聊" }).count() !== 1 ||
            await notices.filter({ hasText: "乙 加入了群聊" }).count() !== 1) throw Error("缺失或重复群聊平台消息");
        if (await timeline.getByText(/甲的请求|本轮网页选区|网页夹具标记/).count() || await composer.inputValue()) throw Error("群聊混入私聊选区或草稿");
      }
      inGroup = false;
    }
  }
  await size(1440);
  await settings();
  await button("停止浏览器").click();
  await button("启动浏览器").waitFor();
  await button("返回工作区").click();
  await button("分享网页").click();
  await page.getByText(/请先在本机的通用设置中启动专用浏览器/).waitFor();
  if (await button("发起主机确认").count()) throw Error("停止后仍能发起分享");
  return "browser-sharing-e2e passed";
}
