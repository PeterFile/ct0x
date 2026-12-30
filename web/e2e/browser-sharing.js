async page => {
  page.setDefaultTimeout(15000);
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
    await button(name, sidebar).click();
    await page.getByRole("heading", { name: name + "的私聊", exact: true }).waitFor();
    if (name === "乙") await size(390);
    await button("分享网页").click();
    const panel = page.getByRole("dialog", { name: "分享网页选区" });
    await panel.getByText(/controlled-model/).waitFor();
    await panel.getByRole("textbox").fill(name + "的请求");
    const request = button("发起主机确认", panel);
    await capture(name === "甲" ? "share-desktop" : "share-mobile", request);
    await request.click();
    await panel.waitFor({ state: "detached" });
    await page.locator(".message-history").getByText(name === "甲" ? "已读[本轮网页选区]" : "收到更新", { exact: true }).first().waitFor();
    if (await page.getByText(/网页夹具标记/).count()) throw Error("选区原文泄露");
    if (name === "乙" && await page.getByText("甲的请求", { exact: true }).count()) throw Error("跨私聊显示了消息");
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
