async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const region = name => page.getByRole("region", { name, exact: true });
  const history = region("项目变更记录");
  const task = region("任务变更记录");
  const timeline = region("消息时间线");
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  const docs = history.getByRole("article").filter({ hasText: "文档成员" });
  const rows = history.getByRole("article");
  const summary = row => row.getByRole("button", { name: /1 个文件有变更/ });
  const message = id => timeline.locator('[data-located="true"][aria-current="location"][data-message="' + id + '"]');
  let patches = 0;
  let taskReads = 0;
  page.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname.endsWith("/changes") && url.searchParams.has("task_id")) taskReads++;
    if (url.pathname.includes("/changes/") && url.pathname.endsWith("/file")) patches++;
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "项目").click();
  await button(page, "群").click();
  const projectRead = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname.endsWith("/changes") && !url.searchParams.has("channel_id");
  });
  await button(page, "频道侧栏").click();
  await button(page, "更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).press("Enter");
  await button(page, "历史记录").press("Enter");
  const { items } = await (await projectRead).json();
  const guide = items.find(run => run.channel_name === "文档");
  const first = items.find(run => run.files[0].path === "first.txt");
  await docs.waitFor();
  if (items.length !== 3 || await rows.count() !== 3 || patches || taskReads ||
      !(await docs.innerText()).includes("#文档 " + guide.task_title) ||
      await docs.locator("time").getAttribute("datetime") !== guide.created_at ||
      !(await summary(docs).innerText()).includes("工作树未合入")) throw new Error("项目范围、来源或按需读取有误");
  await page.screenshot({ path: "project.png" });
  if (await docs.getByText("定位", { exact: true }).count() !== 1 ||
      await button(docs, "定位成员消息").innerText() !== "成员消息" ||
      await button(docs, "定位触发消息").innerText() !== "触发消息") throw Error("跨频道定位入口有误");
  await button(docs, "定位成员消息").press("Enter");
  await message(guide.reply_message_id).getByText("文档修改", { exact: true }).waitFor();
  await page.screenshot({ path: "located-reply.png" });
  await button(page, "频道侧栏").click();
  await button(page, "更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).click();
  await button(page, "历史记录").click();
  await button(rows.first(), "定位触发消息").click();
  await message(items[0].trigger_message_id).waitFor();
  await page.screenshot({ path: "located-source.png" });
  await button(page, "频道侧栏").click();
  await button(region("任务列表"), "请修改文件并发布结果 已完成").click();
  await button(region("任务详情"), "更多任务操作").click();
  const expand = page.getByRole("menuitem", { name: "任务变更", exact: true });
  await expand.waitFor();
  if (taskReads || patches) throw new Error("任务详情提前读取变更");
  await expand.press("Enter");
  await task.getByText("first.txt").waitFor();
  if (await task.getByRole("article").count() !== 2 || (await task.innerText()).includes("文档成员")) throw new Error("任务范围错误");
  await page.setViewportSize({ width: 390, height: 844 });
  await task.scrollIntoViewIfNeeded();
  if (await task.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("任务变更窄屏溢出");
  await page.screenshot({ path: "task-mobile.png" });
  await summary(task.getByRole("article").first()).press("Enter");
  await dialog.getByText("第二轮修改", { exact: true }).waitFor();
  if (patches !== 1 || (await dialog.innerText()).includes("第一轮修改")) throw new Error("所选轮次与补丁不符");
  await page.screenshot({ path: "diff-mobile.png" });
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await button(task.getByRole("article").last(), "定位成员消息").press("Enter");
  await message(first.reply_message_id).getByText("第一轮修改", { exact: true }).waitFor();
  await page.reload();
  await button(page, "频道侧栏").click();
  await button(page, "更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).click();
  await button(page, "历史记录").click();
  await docs.waitFor();
  if (await history.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("项目变更窄屏溢出");
  await page.screenshot({ path: "project-mobile.png" });
  await summary(docs).click();
  await dialog.getByText("文档修改", { exact: true }).waitFor();
  const other = await page.context().browser().newPage();
  try {
    await other.goto(page.url());
    await button(other, "项目").click();
    await button(other, "文档").click();
    await button(other, "管理频道 文档").locator("..").hover();
    await button(other, "管理频道 文档").click();
    await button(other, "归档").click();
    await other.locator(".im-chat-header").getByText("已归档", { exact: true }).waitFor();
    await other.getByText("此频道只读，恢复归档后可继续协作。", { exact: true }).waitFor();
    await dialog.waitFor({ state: "detached" });
    await rows.first().waitFor();
    if (await docs.count() || await rows.count() !== 2) throw new Error("归档频道后历史未同步");
    await page.screenshot({ path: "archived.png" });
  } finally {
    await other.close();
  }
  return "change-history-e2e passed";
}
