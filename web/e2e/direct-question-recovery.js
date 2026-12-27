async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const frame = page.locator(".write-journal");
  const capture = async (name, target) => {
    await target.scrollIntoViewIfNeeded();
    const ok = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const box = node.getBoundingClientRect();
      return document.documentElement.scrollWidth <= innerWidth && box.x >= 0 && box.right <= innerWidth &&
        node.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
    });
    await page.screenshot({ path: name + ".png", animations: "disabled" });
    if (!ok) throw Error(name + " 操作被遮挡或横向溢出");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  const chat = button(/^私聊 校对变更/, page.locator("#project-list"));
  const unread = chat.getByText(/^未读 /);
  await unread.waitFor();
  await chat.click();
  await unread.waitFor({ state: "hidden" });
  const allow = button("仅允许本次");
  await page.getByText("git diff --stat", { exact: true }).waitFor();
  await allow.click({ trial: true });
  await capture("permission-1440", allow);
  let writes = 0;
  await page.route("**/me/decisions/*/answer", async route => {
    writes++;
    const source = route.request().postDataJSON();
    if (source.permission !== "allow_once" || source.permanent || !source.direct_source?.message_id || source.chat_source) throw Error("授权范围有误");
    const original = await route.fetch();
    if (!original.ok()) throw Error("提交失败 " + original.status());
    const saved = await original.json();
    if (saved.answer_progress !== "saved" || saved.direct_chat_id !== source.direct_source.direct_chat_id ||
      saved.question.facts || !saved.answer_message_id) throw Error("授权回执不完整或泄漏临时命令");
    await route.fulfill({ response: original, json: { ...saved, direct_chat_id: "1234567890abcdef1234567890abcdef" } });
  });
  await allow.click();
  await page.getByText("已核对本次变更。", { exact: true }).first().waitFor();
  await button("工作区设置").click();
  let block = true;
  let reads = 0;
  await page.route("**/direct-chats/*/decisions*", async route => {
    if (block) {
      reads++;
      await route.fulfill({ status: 200, contentType: "application/json", body: "{" });
    } else await route.continue();
  });
  const unavailable = page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/decisions") && r.request().method() === "GET");
  await button(/^写入待确认/).click();
  await unavailable;
  const refresh = button("重新读取问题", frame);
  await refresh.waitFor();
  if (!reads || writes !== 1 || await button("清除失效记录", frame).count() || !await button("重试原请求", frame).isDisabled()) {
    throw Error("读取失败时允许重放授权或删除待确认的操作");
  }
  await capture("unavailable-1440", refresh);
  block = false;
  await refresh.click();
  const verify = button("核对已答回执", frame);
  await verify.waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await capture("verify-390", verify);
  await verify.click();
  await frame.getByText("本浏览器暂无待确认的写入", { exact: true }).waitFor();
  await button("关闭设置，返回聊天").click();
  const history = page.getByRole("region", { name: "消息时间线" });
  const receipt = history.getByText(/^工作已恢复/);
  await receipt.waitFor();
  const other = await page.context().newPage();
  await other.setViewportSize({ width: 1440, height: 900 });
  await other.goto(new URL(page.url()).origin);
  const tree = other.locator("#project-list");
  await button("变更试验", tree).click();
  await button("管理项目 变更试验", tree).click();
  await button("永久删除项目", other).click();
  const modal = other.getByRole("dialog", { name: "永久删除项目" });
  await modal.getByRole("textbox", { name: "输入名称 变更试验 确认" }).fill("变更试验");
  const update = page.waitForResponse(r => r.ok() && /\/direct-chats\/[^/]+\/decisions$/.test(new URL(r.url()).pathname));
  const [deleted] = await Promise.all([
    other.waitForResponse(r => r.request().method() === "DELETE" && /\/projects\/[^/]+$/.test(new URL(r.url()).pathname)),
    button("确认永久删除", modal).click(),
  ]);
  if (!deleted.ok()) throw Error("未能删除临时项目");
  await other.close();
  await page.bringToFront();
  await page.getByText(/此私聊仅保留只读历史/).waitFor();
  await update;
  await receipt.waitFor();
  if (await history.getByText("git diff --stat", { exact: true }).count() || await button("仅允许本次").count() ||
    await page.getByRole("textbox", { name: "消息", exact: true }).count()) throw Error("只读历史仍有临时操作或发送入口");
  await capture("retained-390", receipt);
  if (writes !== 1) throw Error("核对已答回执时重发了授权");
  return "direct-question-recovery-e2e passed";
}
