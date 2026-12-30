async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const menu = page.getByRole("dialog", { name: "子区", exact: true });
  const branch = button(page, "子区 整理导出");
  const waiting = "整理导出，1 项待答";
  const checkDraft = async (address, draft, heading) => {
    await heading.waitFor();
    const form = page.getByRole("form", { name: address, exact: true });
    const editor = form.getByRole("textbox", { name: "消息", exact: true });
    await editor.waitFor();
    if (await editor.getAttribute("aria-description") !== address || await editor.inputValue() !== draft) {
      throw Error("输入框目的地或草稿不符，预期" + address);
    }
  };
  await page.setViewportSize({ width: 1280, height: 800 });
  await button(page, "项目").click();
  await button(page, "群").click();
  const tip = page.getByRole("tooltip");
  const checkTip = async (name, side, text = name) => {
    const trigger = button(page, name);
    if (await trigger.getAttribute("title") !== null) throw Error(name + "仍使用浏览器默认提示");
    await trigger.hover();
    await tip.filter({ hasText: text }).waitFor();
    if (await tip.getAttribute("data-side") !== side) throw Error(name + "提示方向错误");
    const box = await tip.boundingBox();
    if (!box || box.x < 0 || box.y < 0 || box.x + box.width > 1280 || box.y + box.height > 800) throw Error(name + "提示超出窗口");
  };
  const inboxButton = button(page, "收件箱");
  await inboxButton.hover();
  if (await inboxButton.getAttribute("title") || await inboxButton.getAttribute("data-tip") || !await inboxButton.getByText("收件箱", { exact: true }).isVisible()) throw Error("已具名的收件箱不应再有同名提示");
  await page.screenshot({ path: "inbox-tip.png" });
  await checkTip("添加附件或引用文件、任务", "above", "附件");
  await page.screenshot({ path: "composer-tip.png" });
  await input.fill("频道草稿");
  await checkDraft("发到 #群", "频道草稿", page.getByRole("heading", { name: "群", exact: true }));
  await button(page, "子区").press("Enter");
  await menu.getByRole("searchbox").waitFor();
  await checkTip("创建", "below");
  await page.screenshot({ path: "dialog-tip.png" });
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "hidden" });
  if (!await button(page, "子区").evaluate(el => el === document.activeElement)) throw Error("关闭弹窗未返回子区按钮");
  await button(page, "子区").click();
  await button(menu, "创建").click();
  await menu.getByLabel("子区名称", { exact: true }).fill("整理导出");
  const reference = button(menu, "引用文件或任务");
  await reference.press("Enter");
  const picker = page.getByRole("dialog", { name: "引用文件或任务", exact: true });
  await picker.getByRole("searchbox").waitFor();
  if (await page.locator("dialog[open]").count() !== 1 || await menu.isVisible()) throw Error("选择引用时子区弹窗没有暂停");
  await page.keyboard.press("Escape");
  await picker.waitFor({ state: "hidden" });
  if (!await reference.evaluate(node => document.activeElement === node) || await menu.getByLabel("子区名称", { exact: true }).inputValue() !== "整理导出") {
    throw Error("退出引用选择器时丢失创建草稿或原焦点");
  }
  await menu.getByLabel("需求", { exact: true }).fill("整理导出样本");
  const assignee = menu.getByRole("combobox", { name: "负责人", exact: true });
  if (await page.evaluate(() => CSS.supports("appearance", "base-select"))) {
    const before = await assignee.inputValue();
    await assignee.press("Space");
    await page.keyboard.press("End");
    if (!await assignee.evaluate(node => node.querySelector("option:focus-visible")?.selected === false)) {
      throw Error("键盘没有移到未选中的负责人");
    }
    await page.keyboard.press("Escape");
    if (!await menu.isVisible() || await assignee.inputValue() !== before || !await assignee.evaluate(node => node === document.activeElement)) {
      throw Error("取消选择改变了负责人或丢失焦点");
    }
    await assignee.click();
    await assignee.getByRole("option", { name: "小林", exact: true }).click();
  } else {
    await assignee.selectOption({ label: "小林" });
  }
  const selected = await assignee.inputValue();
  if (!selected) throw Error("未选中负责人");
  const [created] = await Promise.all([
    page.waitForRequest(request => request.method() === "POST" && request.url().endsWith("/subareas")),
    button(menu, "创建并开始").click(),
  ]);
  const submitted = created.postDataJSON();
  if (submitted.assignee_member_id !== selected || submitted.title !== "整理导出" || submitted.description !== "整理导出样本") {
    throw Error("创建子区时提交的负责人或草稿不符");
  }
  const choice = root => root.getByRole("radio", { name: "JSON", exact: true });
  await timeline.getByText("选择导出格式", { exact: true }).waitFor();
  await page.getByRole("status", { name: "待我处理：1" }).waitFor();
  await branch.waitFor();
  if (await branch.getAttribute("aria-current") !== "page") throw Error("未选中当前子区");
  await page.screenshot({ path: "subarea-options.png" });
  await choice(timeline).check({ timeout: 12000 });
  await button(page, "群").click();
  await branch.waitFor({ state: "detached" });
  await button(timeline, waiting).click();
  if (!await choice(timeline).isChecked()) throw Error("主频道入口丢失了子区选项");
  await button(page, "子区").click();
  await menu.getByText(/小林：选择导出格式/).waitFor();
  await page.screenshot({ path: "subarea-list.png" });
  await button(menu, waiting).click();
  if (!await choice(menu).isChecked()) throw Error("顶栏子区列表丢失了子区选项");
  await button(menu, "关闭子区").click();
  await button(page, "收件箱").click();
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  await inbox.getByRole("tab", { name: "待我处理", exact: true }).click();
  if (!await choice(inbox).isChecked()) throw Error("收件箱丢失了子区选项");
  await button(inbox, "关闭收件箱").click();
  await timeline.getByText("整理导出", { exact: true }).click();
  await button(timeline, "确认答复").click();
  await timeline.getByText("工作已恢复 JSON", { exact: true }).waitFor();
  await timeline.getByRole("form", { name: "纳入周末样本吗？" }).waitFor();
  if (await input.inputValue()) throw Error("主频道草稿串入子区");
  await input.fill("子区草稿");
  await checkDraft("发到 整理导出", "子区草稿", page.getByRole("region", { name: "当前子区" }).getByText("整理导出", { exact: true }));
  await page.reload();
  await timeline.getByRole("form", { name: "纳入周末样本吗？" }).waitFor();
  if (await input.inputValue() !== "子区草稿") throw Error("刷新丢失子区草稿");
  await button(page, "返回主频道").click();
  await button(timeline, waiting).click();
  if (await input.inputValue() !== "频道草稿") throw Error("频道草稿丢失");
  await timeline.getByRole("radio", { name: "是", exact: true }).check();
  await button(page, "子区").click();
  await button(menu, waiting).click();
  if (!await menu.getByRole("radio", { name: "是", exact: true }).isChecked()) throw Error("两个入口的答复草稿不一致");
  await page.screenshot({ path: "subarea-question.png" });
  await button(menu, "确认答复").click();
  await menu.getByRole("region", { name: "已完成" }).getByText("整理导出", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await menu.getByRole("searchbox").fill("导出");
  if (await menu.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("窄屏子区弹层溢出");
  await page.screenshot({ path: "subarea-list-mobile.png" });
  await menu.getByText("整理导出", { exact: true }).click();
  await timeline.getByText("已整理周末样本。", { exact: true }).waitFor();
  if (await input.inputValue() !== "子区草稿") throw Error("完工丢失草稿");
  if (await page.locator(".im-chat-header").evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("窄屏工具栏溢出");
  await page.screenshot({ path: "subarea-completed.png" });
  await button(page, "返回主频道").click();
  await timeline.getByRole("button", { name: /^整理导出 .*已完成$/ }).waitFor();
  if (await timeline.getByText(/已整理周末样本/).count() !== 1) throw Error("完工短报缺失或重复");
  await button(page, "子区").locator("svg").first().waitFor();
  await button(page, "频道侧栏").click();
  const tabs = page.getByRole("navigation", { name: "频道侧栏" });
  await button(tabs, "详情").waitFor();
  if (await button(page, "频道待办").count()) throw Error("仍有单独的频道待办入口");
  await page.screenshot({ path: "sidebar-mobile.png" });
  await page.getByRole("region", { name: "任务列表" }).waitFor();
  const settings = page.locator("#channel-context");
  await settings.getByLabel("默认接话人").waitFor();
  if (await settings.getByRole("textbox", { name: /名称/ }).inputValue() !== "群" ||
      await settings.getByRole("button", { name: /^成员头像/ }).count()) throw Error("频道设置应直接显示当前频道表单");
  await button(settings, "更多频道操作").click();
  await page.getByRole("menuitem", { name: "归档与删除" }).click();
  await button(page.getByRole("dialog", { name: "频道设置" }), "关闭弹窗").click();
  await button(page, "返回聊天").click();
  await page.setViewportSize({ width: 1864, height: 946 });
  await button(page, "子区").click();
  await menu.getByRole("button", { name: /切换为右侧分栏/ }).click();
  await menu.getByText("整理导出", { exact: true }).click();
  const split = page.locator("#subarea-split");
  await split.waitFor();
  await split.getByRole("form", { name: "发到 整理导出", exact: true }).waitFor();
  await page.locator("#channel-chat").getByRole("form", { name: "发到 #群", exact: true }).waitFor();
  for (const name of ["频道侧栏", "成员"]) {
    await button(page, name).click();
    await page.locator("#channel-context").waitFor();
    await page.screenshot({ path: name + ".png" });
    const [chat, area, detail] = await Promise.all(["channel-chat", "subarea-split", "channel-context"].map(id => page.locator("#" + id).boundingBox()));
    if (!area || chat.x + chat.width > area.x || area.x + area.width > detail.x || detail.x + detail.width < 1863) {
      throw Error(name + "面板没有在子区右侧独立显示");
    }
    if (await split.getByRole("textbox", { name: "消息", exact: true }).inputValue() !== "子区草稿") throw Error("切换面板丢失子区草稿");
  }
  const resizePane = async (label, pane) => {
    const divider = page.getByRole("separator", { name: label });
    const before = await pane.boundingBox();
    const box = await divider.boundingBox();
    await page.mouse.move(box.x + 4, box.y + 90);
    await page.mouse.down();
    await page.mouse.move(box.x - 60, box.y + 90, { steps: 5 });
    await page.mouse.up();
    if (Math.abs((await pane.boundingBox()).width - before.width - 64) > 1) throw Error(label + "拖动失败");
    await divider.press("ArrowRight");
    if (Math.abs((await pane.boundingBox()).width - before.width - 48) > 1) throw Error(label + "键盘调整失败");
    return before.width;
  };
  const context = page.locator("#channel-context");
  const areaWidth = await resizePane("调整子区宽度", split);
  const sidebarWidth = await resizePane("调整右栏宽度", context);
  const reloadWidths = async (area, sidebar) => {
    await page.reload();
    await split.waitFor();
    await context.waitFor();
    if (Math.abs((await split.boundingBox()).width - area) > 1 ||
        Math.abs((await context.boundingBox()).width - sidebar) > 1) throw Error("刷新后未分别恢复栏宽");
  };
  await reloadWidths(areaWidth + 48, sidebarWidth + 48);
  await page.getByRole("separator", { name: "调整右栏宽度" }).dblclick();
  await reloadWidths(areaWidth + 48, sidebarWidth);
  await page.getByRole("separator", { name: "调整子区宽度" }).press("Enter");
  await reloadWidths(areaWidth, sidebarWidth);
  await button(split, "关闭子区").click();
  if (!await page.locator("#channel-context").isVisible()) throw Error("关闭子区时误关成员名单");
  return "subareas-e2e passed";
}
