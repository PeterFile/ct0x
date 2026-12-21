async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const card = timeline.getByRole("region", { name: "方案", exact: true });
  const send = async text => {
    await input.fill(text);
    await button(page, "发送").click();
  };
  await page.setViewportSize({ width: 1280, height: 800 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await send("你好");
  await timeline.getByText("可以一起讨论。").waitFor();
  if (await card.count()) throw Error("普通聊天出现方案卡");

  const intro = "先讨论怎么整理导出说明。";
  await send(intro);
  await card.getByText("补充空文件示例。").waitFor();
  await card.getByRole("heading", { level: 2, name: "方案" }).waitFor();
  if (await card.evaluate(el => {
    const style = getComputedStyle(el);
    return parseFloat(style.borderLeftWidth) || parseFloat(style.paddingLeft)
      || !["transparent", "rgba(0, 0, 0, 0)"].includes(style.backgroundColor)
      || Math.abs(el.getBoundingClientRect().left - el.parentElement.getBoundingClientRect().left) > 1;
  })) throw Error("讨论中的建议被包装成独立卡片");
  if (await card.getByRole("button").count() || await timeline.getByText(/查看关联任务|查看追踪|等待确认/).count()) {
    throw Error("展示方案不应触发任务、步骤或确认");
  }
  const link = card.getByRole("link", { name: "格式约定" });
  await link.focus();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Tab");
  if (!await link.evaluate(el => el === document.activeElement)) throw Error("无法通过键盘访问方案链接");
  await page.screenshot({ path: "discussion.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await link.waitFor();
  if (await card.count() !== 1 || await card.evaluate(el => el.scrollWidth > el.clientWidth + 1 || el.getBoundingClientRect().right > innerWidth)) {
    throw Error("窄屏重新载入后方案重复或超出屏幕");
  }
  await page.screenshot({ path: "discussion-mobile.png" });

  await page.setViewportSize({ width: 1280, height: 800 });
  const source = timeline.getByRole("article").filter({ has: page.locator(".chat-markdown").getByText(intro, { exact: true }) });
  if (await source.count() !== 1) throw Error("原始讨论消息不唯一");
  await source.hover();
  await button(source, "回复").click();
  await send("现在开工。");
  await timeline.getByText("已按原要求整理导出说明。").waitFor();
  if (await card.count() !== 1) throw Error("开工后方案丢失或重复");
  await page.screenshot({ path: "started.png" });
  return "plan-card-e2e passed";
}
