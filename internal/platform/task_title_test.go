package platform

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompactTaskTitle(t *testing.T) {
	cases := []struct {
		name     string
		primary  string
		fallback string
		want     string
	}{
		{
			name:     "concise primary preserved",
			primary:  "开发待办网页前端",
			fallback: "请帮我开发一个待办网页前端，需要支持增删改查和筛选。",
			want:     "开发待办网页前端",
		},
		{
			name:     "mixed concise primary preserved",
			primary:  "梳理多 Agent 任务协作需求",
			fallback: "把所有多 Agent 的讨论、派工和交接要求重新整理一遍",
			want:     "梳理多 Agent 任务协作需求",
		},
		{
			name:     "whitespace and newlines collapsed",
			primary:  "  开发待办\n\t网页前端  ",
			fallback: "备选",
			want:     "开发待办 网页前端",
		},
		{
			name:     "strip goal summary prefix fullwidth",
			primary:  "目标摘要：开发待办网页前端。",
			fallback: "备选",
			want:     "开发待办网页前端",
		},
		{
			name:     "strip goal summary prefix ascii",
			primary:  "目标摘要:  梳理需求！",
			fallback: "备选",
			want:     "梳理需求",
		},
		{
			name:     "strip goal prefix fullwidth",
			primary:  "目标：核对导出字段；",
			fallback: "备选",
			want:     "核对导出字段",
		},
		{
			name:     "strip goal prefix ascii",
			primary:  "目标: Fix CSV export?",
			fallback: "备选",
			want:     "Fix CSV export",
		},
		{
			name:     "prefix without remainder keeps label word",
			primary:  "目标：",
			fallback: "备选任务",
			want:     "目标",
		},
		{
			name:     "strip wrapping quotes and trailing punctuation",
			primary:  "“目标摘要：开发待办网页前端。”",
			fallback: "备选",
			want:     "开发待办网页前端",
		},
		{
			name:     "strip corner brackets",
			primary:  "「梳理多 Agent 任务协作需求！」",
			fallback: "备选",
			want:     "梳理多 Agent 任务协作需求",
		},
		{
			name:     "keep internal quotes",
			primary:  "修复 \"CSV\" 导出",
			fallback: "备选",
			want:     "修复 \"CSV\" 导出",
		},
		{
			name:     "keep multiple corner bracket pairs",
			primary:  "「甲」与「乙」对照",
			fallback: "备选",
			want:     "「甲」与「乙」对照",
		},
		{
			name:     "long multi-clause chinese extracts first clause",
			primary:  "请帮我开发待办网页前端，需要支持增删改查、筛选和本地持久化保存。",
			fallback: "备选",
			want:     "请帮我开发待办网页前端",
		},
		{
			name:     "short opening clause skipped for valid second clause",
			primary:  "你好，请帮我开发待办网页前端，需要支持增删改查和本地存储。",
			fallback: "备选",
			want:     "你好，请帮我开发待办网页前端",
		},
		{
			name:     "do not split dotted filename",
			primary:  "请修改当前项目目录的 sample.csv 导出列顺序，必须兼容旧版 CSV",
			fallback: "备选",
			want:     "请修改当前项目目录的 sample.csv 导出",
		},
		{
			name:     "do not split numeric thousands comma",
			primary:  "请核对 1,000 条历史记录并且输出完整差异对照说明和验证结果",
			fallback: "备选",
			want:     "请核对 1,000 条历史记录并且输出完整差异对",
		},
		{
			name:     "english sentence extracts first clause before period",
			primary:  "Build a todo web app. Support filtering, editing, and local persistence.",
			fallback: "fallback",
			want:     "Build a todo web app",
		},
		{
			name:     "english long phrase trims at word boundary after rune 8",
			primary:  "Implement workspace collaboration dashboard with live status",
			fallback: "fallback",
			want:     "Implement workspace",
		},
		{
			name:     "english long token with no boundary after rune 8 hard trims to 24",
			primary:  "Fix supercalifragilisticexpialidocious bug in parser",
			fallback: "fallback",
			want:     "Fix supercalifragilistic",
		},
		{
			name:     "strip todo and conventional commit prefixes",
			primary:  "TODO: feat(ui): 优化任务列表和子区侧栏样式，并补齐单元测试与文档说明",
			fallback: "备选",
			want:     "优化任务列表和子区侧栏样式",
		},
		{
			name:     "do not strip ascii label without substantive text",
			primary:  "TODO: 。。。",
			fallback: "备选",
			want:     "TODO",
		},
		{
			name:     "url at start not stripped as label",
			primary:  "https://example.com/api",
			fallback: "fallback",
			want:     "https://example.com/api",
		},
		{
			name:     "do not strip url scheme or split url on colon or dot",
			primary:  "请检查 https://example.com，确认文档是否已经同步更新",
			fallback: "备选",
			want:     "请检查 https://example.com",
		},
		{
			name:     "do not split url query or mid-url after rune 8",
			primary:  "Review docs at https://example.com/search?q=1&b=2 for details",
			fallback: "fallback",
			want:     "Review docs at",
		},
		{
			name:     "do not split time colon",
			primary:  "10:30:45 告警排查：检查数据库连接池耗尽和超时问题",
			fallback: "备选",
			want:     "10:30:45 告警排查",
		},
		{
			name:     "do not split mid-time token",
			primary:  "Check service logs at 10:30:45 for timeout errors",
			fallback: "fallback",
			want:     "Check service logs at",
		},
		{
			name:     "do not split chinese enumeration comma",
			primary:  "梳理前端、后端、测试与部署流程，补齐验收文档与示例",
			fallback: "备选",
			want:     "梳理前端、后端、测试与部署流程",
		},
		{
			name:     "split ascii colon followed by space",
			primary:  "修复前端: 包括列表、筛选、排序、分页和本地存储等功能与完整测试用例",
			fallback: "备选",
			want:     "修复前端",
		},
		{
			name:     "blank primary uses compacted fallback",
			primary:  "   \n\t  ",
			fallback: "目标：请帮我开发待办网页前端，需要支持任务筛选、排序与本地保存。",
			want:     "请帮我开发待办网页前端",
		},
		{
			name:     "punctuation-only primary falls back",
			primary:  "“。。。”",
			fallback: "梳理多 Agent 任务协作需求，补充测试并更新文档。",
			want:     "梳理多 Agent 任务协作需求",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := compactTaskTitle(tc.primary, tc.fallback)
			if got != tc.want {
				t.Fatalf("compactTaskTitle(%q, %q) = %q, want %q", tc.primary, tc.fallback, got, tc.want)
			}
			if utf8.RuneCountInString(got) > maxCompactTaskTitleRunes {
				t.Fatalf("title %q exceeds %d runes", got, maxCompactTaskTitleRunes)
			}
			if strings.TrimRight(got, taskTitleTrimPunct) != got {
				t.Fatalf("title %q retained trailing sentence punctuation", got)
			}
		})
	}
}
