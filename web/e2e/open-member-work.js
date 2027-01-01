async (page, name) => {
  const panel = page.getByRole("complementary", { name: "频道详情" });
  if (await panel.isVisible()) await panel.getByRole("button", { name: "关闭详情", exact: true }).click();
  await page.getByRole("button", { name: /^频道成员/ }).click();
  const directory = page.getByRole("dialog", { name: "频道成员", exact: true });
  await directory.getByRole("button", { name: new RegExp("^成员头像 " + name + "( |$)") }).click();
  await page.getByRole("menuitem", { name: "更多操作", exact: true }).click();
  const response = page.waitForResponse(r => /\/members\/[^/]+\/work$/.test(new URL(r.url()).pathname) && r.ok());
  await page.getByRole("menuitem", { name: "成员工作记录", exact: true }).click();
  await panel.getByRole("heading", { name: new RegExp("^" + name + ".*工作记录$") }).waitFor();
  const records = await (await response).json();
  return { panel, records: records.items, result: page.getByRole("dialog", { name: "工作结果", exact: true }) };
}
