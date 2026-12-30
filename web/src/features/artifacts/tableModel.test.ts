import { describe, expect, it } from "vitest";
import { anchorFor, cellAt, cellDetails, cellText, compareSheets, indexOf, parseArea, relocate, type Sheet } from "./tableModel";
import { officeZip } from "../../test/officeZip";
import { readDelimited, readWorkbook } from "./tableRead";

function csv(text: string): Sheet {
  return readDelimited(new TextEncoder().encode(text), false).sheets[0];
}

describe("读取原始表格", () => {
  it("保留内嵌换行、引号、前导零、空值、不规则行和公式样文本", () => {
    const data = csv('编号,说明,末列\r\n0001,"第一行\r\n第二行,""试卖""",\r\n0002,=SUM(A1:A2)\n\n0003,书,画,多出');
    expect(data.rows).toEqual([
      ["编号", "说明", "末列"], ["0001", '第一行\r\n第二行,"试卖"', ""],
      ["0002", "=SUM(A1:A2)"], [""], ["0003", "书", "画", "多出"],
    ]);
    expect(data.columns).toBe(4);
  });

  it("识别国标编码和不同分隔符，保留字段中的制表符", () => {
    const gbk = Uint8Array.of(0xd6, 0xd0, 0xce, 0xc4, 0x09, 0x22, 0x30, 0x09, 0x31, 0x22);
    expect(readDelimited(gbk, true).sheets[0].rows).toEqual([["中文", "0\t1"]]);
    expect(csv("编号;数值\n12;1,35").rows[1]).toEqual(["12", "1,35"]);
    expect(readDelimited(new TextEncoder().encode("A|B,C"), false, { delimiter: "|" }).sheets[0].rows).toEqual([["A", "B,C"]]);
  });

  it("拒绝损坏的引号、解码失败和超出列限制的文件", () => {
    expect(() => csv('标题\n"不完整')).toThrow("第 2 条记录");
    expect(() => csv('"abc"def')).toThrow("引号");
    expect(() => readDelimited(Uint8Array.of(0xff), false)).toThrow("解码");
    expect(() => csv(",".repeat(16384))).toThrow("超出");
  });
});

describe("核对历史表格", () => {
  const sheet = csv("编号,城市,件数\nA,苏州,9\nB,上海,8");
  const anchor = anchorFor(sheet, cellAt(1, 2));

  it("随唯一编号和表头重新定位，歧义或缺失时只保留原位置", () => {
    expect(anchor).toMatchObject({ kind: "cell", row: 2, col: 3, label: "数据 · C2", quote: "9" });
    expect(relocate(sheet, anchor, true)).toEqual(cellAt(1, 2));
    expect(relocate(csv("件数,编号,城市\n8,B,上海\n12,C,南京\n10,A,苏州"), anchor, false)).toEqual(cellAt(3, 0));
    expect(relocate(csv("件数,编号\n3,A\n9,A"), anchor, false)).toBeUndefined();
    expect(relocate(csv("件数,编号,件数\n9,A,9"), anchor, false)).toBeUndefined();
    expect(relocate(csv("编号,城市\nA,苏州"), anchor, false)).toBeUndefined();
    expect(relocate({ ...sheet, name: "其他" }, anchor, false)).toBeUndefined();
  });

  it("支持跨列区域与列、行批注，不把拆散的区域映射成另一批数据", () => {
    expect(parseArea("zz10:aaa16")).toEqual({ kind: "range", row: 9, col: 701, endRow: 15, endCol: 702 });
    const range = anchorFor(sheet, parseArea("B2:C3")!);
    const column = anchorFor(sheet, { ...parseArea("C1:C3")!, kind: "column" });
    const row = anchorFor(sheet, { ...parseArea("A2:C2")!, kind: "row" });
    const next = csv("件数,城市,编号\n4,杭州,C\n9,苏州,A\n8,上海,B");
    expect(relocate(next, range, false)).toBeUndefined();
    expect(relocate(next, column, false)).toMatchObject({ kind: "column", col: 0, endRow: 3 });
    expect(relocate(next, row, false)).toMatchObject({ kind: "row", row: 2, endCol: 2 });
    expect(relocate(csv("编号,城市,件数\nC,深圳,3\nA,苏州,9\nB,上海,8"), range, false)).toEqual(parseArea("B3:C4"));
  });

  it("比较空值和缺失、合并区域、显示相同但公式不同的单元格", () => {
    expect(compareSheets(csv("1,"), csv("1")).addresses).toEqual([indexOf(0, 1)]);
    const a = csv("1,2"), b = csv("1,2");
    a.rows[0][0] = { type: "n", text: "1", raw: "1", formula: "2-1" };
    b.rows[0][0] = { type: "n", text: "1", raw: "1", formula: "3-2" };
    expect(compareSheets(a, b).addresses).toEqual([0]);
    b.merges.set(0, parseArea("A1:B1")!);
    expect(compareSheets(a, b).mergeChanged).toBe(true);
  });
});

describe("工作簿只读预览", () => {
  function workbook(content: string) {
    return officeZip({
      "xl/workbook.xml": '<workbook><sheets><sheet name="订单" r:id="r1"/><sheet name="汇总" r:id="r2"/></sheets></workbook>',
      "xl/_rels/workbook.xml.rels": '<Relationships><Relationship Id="r2" Type="excel/worksheet" Target="/xl/worksheets/b.xml"/><Relationship Id="r1" Type="excel/worksheet" Target="worksheets/a.xml"/></Relationships>',
      "xl/styles.xml": '<styleSheet><numFmts><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts><cellXfs><xf/><xf numFmtId="164"/><xf numFmtId="10"/></cellXfs></styleSheet>',
      "xl/sharedStrings.xml": "<sst><si><r><t>销售</t></r><r><t>订单</t></r></si></sst>",
      "xl/worksheets/a.xml": content,
      "xl/worksheets/b.xml": '<worksheet><sheetData><row><c t="inlineStr" r="A1"><is><t>合计</t></is></c></row></sheetData></worksheet>',
    });
  }

  it("读取工作表顺序、合并、日期、百分比、缓存公式和缺失缓存", async () => {
    const file = workbook('<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c></row>' +
      '<row><c r="A2" s="1"><v>46296</v></c><c r="B2" s="2"><v>0.13</v></c>' +
      '<c r="C2"><f>1+2</f><v>4</v></c><c r="D2"><f>HYPERLINK("https://example.invalid")</f></c></row>' +
      '</sheetData><mergeCells><mergeCell ref="A1:D1"/></mergeCells></worksheet>');
    const { sheets } = await readWorkbook(file);
    expect(sheets.map(s => s.name)).toEqual(["订单", "汇总"]);
    expect(sheets[0].rows[0][0]).toBe("销售订单");
    expect(sheets[0].merges.get(3)).toMatchObject({ row: 0, col: 0, endRow: 0, endCol: 3 });
    expect(sheets[0].rows[1].map(cellText)).toEqual(["2026-10-01", "13.00%", "4", ""]);
    expect(cellDetails(sheets[0].rows[1][2])).toContain("=1+2 · 缓存结果 4");
    expect(cellDetails(sheets[0].rows[1][3])).toContain("无缓存结果");
    expect(sheets[1].rows[0][0]).toBe("合计");
  });

  it("拒绝异常表格坐标、无效 XML 和文档类型声明", async () => {
    await expect(readWorkbook(workbook('<worksheet><mergeCell ref="A1:XFD1048576"/></worksheet>'))).rejects.toThrow("超出");
    await expect(readWorkbook(workbook("<worksheet>"))).rejects.toThrow("不完整");
    await expect(readWorkbook(workbook("<!DOCTYPE worksheet><worksheet/>"))).rejects.toThrow("文档类型");
  });
});
