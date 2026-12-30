async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  let calls = 0;
  page.on("request", request => {
    if (/\/(browser-device|browser-messages)$/.test(new URL(request.url()).pathname)) calls++;
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  await button("通用设置", page.getByRole("navigation", { name: "工作区导航" })).click();
  await page.getByRole("heading", { name: "界面语言" }).waitFor();
  if (await button("启动浏览器").count() || await page.getByRole("region", { name: "专用浏览器" }).count()) throw Error("团队设置显示了个人浏览器");
  await page.screenshot({ path: "team-settings.png", animations: "disabled" });
  await button("返回工作区").click();
  await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
  await button("组员", page.locator("#project-list")).click();
  await page.getByRole("textbox", { name: "消息", exact: true }).waitFor();
  if (await button("分享网页").count() || calls) throw Error("团队私聊尝试使用个人浏览器");
  await page.screenshot({ path: "team-chat.png", animations: "disabled" });
  return "browser-team-e2e passed";
}
