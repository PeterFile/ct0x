async page => {
  page.setDefaultTimeout(12000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const question = timeline.getByRole("article").filter({ hasText: "纳入周末样本吗？" });
  const writes = [];
  page.on("request", req => {
    const path = new URL(req.url()).pathname;
    if (req.method() === "POST" && /\/(answer|messages)$/.test(path)) writes.push({ path, body: req.postDataJSON() });
  });
  await page.setViewportSize({ width: 1380, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await timeline.getByText("选择导出格式", { exact: false }).first().waitFor();
  await page.getByRole("status", { name: "待我处理：1" }).waitFor();
  await input.fill("我选 CSV");
  await button(page, "发送答复").waitFor();
  await page.screenshot({ path: "choice.png" });
  await input.press("Enter");
  await question.waitFor();
  await page.getByRole("status", { name: "待我处理：2" }).waitFor();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const waiting = page.getByRole("menu").getByRole("group", { name: "待答问题" });
  async function openQuestions() {
    await button(page, "频道侧栏").click();
    await button(page, "频道管理").click();
    await panel.getByRole("button", { name: /^成员头像 导出成员/ }).click();
    await waiting.getByRole("menuitem", { name: "是否另外备份？" }).waitFor();
  }
  await openQuestions();
  await waiting.getByRole("menuitem", { name: "纳入周末样本吗？" }).click();
  await panel.getByRole("heading", { name: "纳入周末样本吗？" }).waitFor();
  await button(panel, "关闭详情").click();
  await input.fill("只看工作日");
  if (await button(page, "发送答复").count()) throw Error("并行问题被错误选择");
  await question.hover();
  await button(question, "回复").click();
  await button(page, "发送答复").waitFor();
  const files = page.getByRole("list", { name: "随消息发送的附件" });
  await page.locator('input[type="file"]').setInputFiles({ name: "样本.txt", mimeType: "text/plain", buffer: Buffer.from("仅附件") });
  await button(files, "样本.txt").waitFor();
  await button(page, "发送").waitFor();
  if (await button(page, "发送答复").count()) throw Error("附件不能作为问题答案");
  await page.reload();
  await question.waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  if (await input.inputValue() !== "只看工作日") throw Error("重连后草稿丢失");
  await button(files, "样本.txt").waitFor();
  if (await button(page, "发送答复").count() || writes.length !== 1) throw Error("恢复的附件被当作答复");
  await page.screenshot({ path: "answer-draft-with-file.png" });
  await button(files, "移除附件 样本.txt").click();
  await button(page, "发送答复").waitFor();
  await page.screenshot({ path: "quoted.png" });
  await button(page, "发送答复").click();
  await timeline.getByText("已按选择继续导出", { exact: true }).waitFor();
  await page.getByRole("status", { name: "待我处理：1" }).waitFor();
  if (writes.length !== 2 || writes.some(w => !w.path.endsWith("/answer") || !w.body.chat_source?.message_id || "attachment_ids" in w.body) ||
    writes[0].body.text !== "我选 CSV" || writes[1].body.text !== "只看工作日" ||
    writes[0].body.chat_source.message_id === writes[1].body.chat_source.message_id) throw Error("聊天未按原始问题提交答复");
  if (await timeline.getByText("只看工作日", { exact: true }).count() !== 1) throw Error("重复保存了自然语言答复");
  const answer = timeline.getByRole("article").filter({ hasText: "只看工作日" });
  await button(answer, "纳入周末样本吗？").waitFor();
  await answer.getByText("你", { exact: true }).waitFor();
  await page.screenshot({ path: "resumed.png" });
  await openQuestions();
  if (await waiting.getByRole("menuitem").count() !== 1) throw Error("成员面板仍列出已回答的问题");
  await page.screenshot({ path: "member-remaining.png" });
  await page.keyboard.press("Escape");
  await button(panel, "关闭详情").click();
  await button(page, "收件箱").click();
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  await button(inbox, "已答回执").click();
  await inbox.getByText("工作已恢复 · 我选 CSV", { exact: true }).waitFor();
  await inbox.getByText("工作已恢复 · 只看工作日", { exact: true }).click();
  await inbox.getByText("纳入周末样本吗？", { exact: true }).waitFor();
  await page.screenshot({ path: "answer-receipts.png" });
  return "chat-answers-e2e passed";
}
