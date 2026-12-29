# Agent Workspace design guide

A channel should be easy to read while several agents work at once. Give the conversation the most space. Make the next question easy to find. Keep the project tree quiet and put supporting details within reach of the message that prompted them.

Use Linear's dark product UI as the visual reference. Set a near-black navigation column beside a slightly lighter reading area. Align compact rows, soften dividers and reserve color for small, meaningful details. Keep tool activity, tasks and decisions attached to the messages they belong to.

Apply this guide to new and revised screens. See the [project overview](README.md) for the vision and core features. Check permissions and state transitions against the relevant implementation and tests. Use [tokens.css](web/src/tokens.css) for shared values. Pixel equivalents below assume a 16px root font size. Write interface copy and errors in Simplified Chinese. Bold Chinese text quotes the UI.

## One task across the workspace

An agent preparing a weekly report asks whether to include weekends. Give the question room for an answer wherever the user opens it. Elsewhere, one row is enough.

| Where | At a glance | On demand |
| --- | --- | --- |
| Main channel | The agent's finding and a single row for the subarea | Expand **1 项待答** on the [subarea row](web/src/features/chat/Subareas.tsx) to answer in place. |
| Task list | A title, status mark, creation time, ID and assignee avatar | Open the task for the owner, goal, pending question and activity. |
| Subarea | The owner and full status above the discussion | Inspect the steps and file changes for a particular reply. |
| Inbox | The project, source channel or subarea, and the question | Compare options, add a note or jump to the original message. |
| Receipt | **答复已保存** confirms that the answer was saved. | Expand to see the question, the choice to include weekdays only, and any note. |

These views share one answer draft and one receipt. Collapse the options after saving. If the work is still queued, the task stays at **待开始**.

## Color and depth

Group related content with alignment and spacing. Use a hairline between regions that scroll independently. Reserve visible shadows for elements that float above the conversation, such as menus, profile popovers and dialogs.

| Role | Token | Value | Treatment |
| --- | --- | --- | --- |
| Window and project tree | `--color-canvas` | `#0b0b0c` | Keep the navigation background continuous. |
| Inset fields | `--color-inset` | `#101012` | Recess search fields into the header. |
| Right pane and settings navigation | `--color-aside` | `#131315` | Stay slightly darker than the conversation. |
| Channel and subarea | `--color-panel` | `#161618` | Place messages directly on the panel. |
| Question form | `--color-surface` | `#1c1c1f` | Give related questions one shared background. |
| Composer | `--color-composer` | `#202024` | Enclose the quote, attachments and text together. |
| Menus and tooltips | `--color-floating` | `#2a2a2f` | Group options with space inside one outline. |
| Current row | `--color-selected` | `#303036` | Lighten the row and its label. |
| Keyboard focus | `--color-selected-strong` | `#3a3a42` | Keep focus distinct even on a selected row. |

- **Text.** Use `--color-heading` for headings and the current item, `--color-text` for body copy, `--color-secondary` for explanations and `--color-muted` for timestamps and inactive navigation. On lighter popovers, use at least the secondary tone for explanations. Maintain at least 4.5:1 contrast for normal text against its actual background.
- **Accents.** Use `--color-link` for links. Give a form one primary action with `--color-brand` at rest and `--color-brand-hover` on hover. In task rows, color only the status mark. Keep names neutral. Use solid fills and static status marks. Reserve gradient masks for fading messages under floating conversation headers. Avoid decorative gradients, glow, blinking dots and colored edge stripes. Let avatars, file additions and deletions, and syntax highlighting carry their own colors.
- **Edges.** Leave floating conversation headers borderless. Use `--border-rule` below other headers and `--border-strong` around floating panels. Apply `corner-shape: superellipse(1.5)` from `tokens.css` to rounded rectangular boxes, with an `@supports` fallback to `round` and slightly smaller radii (`4 / 6 / 8 / 14 / 16 / 20 / 20px`) on engines without `corner-shape`. Exempt circular elements (`50%`) and pills (`--radius-pill` or `rounded-full`) with explicit `corner-shape: round`. Reserve pills for counts and leave ordinary labels and group headings unboxed.

| Role | Token | Superellipse | Fallback |
| --- | --- | --- | --- |
| Inline code, micro chips and badges | `--radius-xs` | `5px` | `4px` |
| Compact rows, icon buttons and tooltips | `--radius-sm` | `8px` | `6px` |
| Buttons, fields, switches and nested options | `--radius-control` | `10px` | `8px` |
| Cards, pickers and dropdown menus | `--radius-card` | `16px` | `14px` |
| Popovers, toasts and floating panels | `--radius-overlay` | `18px` | `16px` |
| Main panes and large workspaces | `--radius-surface` | `22px` | `20px` |
| Dialogs and drawers | `--radius-modal` | `24px` | `20px` |
| Pills, tracks and counts | `--radius-pill` | `999px` (`round`) | `999px` (`round`) |

For concentric nested boxes, derive `inner radius = outer radius - inset`, where `inset = padding + outer border width`. When generous reading padding separates content from the outer edge, floor the inner radius at `--radius-sm` or `--radius-xs`.

Reference color and radius tokens in component CSS and TSX. Define new colors in `tokens.css` and check them against their default, hover and focus backgrounds. Keep raw hex colors and raw pixel radii out of component stylesheets and Tailwind classes.

## Typography and density

Use the system stack in `--font-ui` for Chinese and Latin text. Use `--font-mono` for paths, commands, code and identifiers. Set times, usage figures and costs in tabular numerals so updates leave adjacent columns in place.

| Content | Size | Layout |
| --- | --- | --- |
| Counts and task timestamps | `--text-micro` 11px | Right-align counts. Keep task timestamps beside the task ID. |
| Group headings, message times and hints | `--text-meta` 12px | Use weight to separate headings from metadata. |
| Navigation, tasks and menu items | `--text-compact` 13px | Center icons vertically and leave room for trailing actions. |
| Workspace title, fields and answer choices | `--text-small` 14px | Align related labels on a common baseline. |
| Conversation | `--text-body` 15px | Use `--leading-chat` at 1.56 for multiline Chinese text. |
| Detail title | `--text-title` 18px | Use inside a detail view. Keep persistent headers compact. |

Use weight 400 for body text, 500 for buttons and 600 for headings and unread items. Use the UI font for menus and options. Mark selection with background, text color or an underline. Keep font weight and dimensions stable when selection changes. When space runs short, drop optional descriptions first, then truncate names. Let questions, errors and the consequences of an action wrap. Always show the full subarea status.

Keep channel rows at least 28px high and task rows at least 30px high. Standard form controls are 36px high. Use the spacing scale from `--space-1` to `--space-6`. Allow 4 to 8px between an icon and its label, 12 to 16px between groups and 24 to 32px around reading areas.

## Workspace layout

The [app shell](web/src/shell/AppShell.tsx) gives the project tree, channel, split subarea and right pane their own 44px headers. Align their bottom edges. Put titles on the left and actions on the right. When the right pane opens, the channel header ends at the edge of the conversation. Avoid a second toolbar across the window.

On desktop, treat the conversation and right pane as one continuous work area. Round the exposed outer corners and use a single internal divider. Avoid shadows around individual columns. Reduce outer margins on small screens to preserve reading width.

- **Project tree.** Place the workspace name and project actions at the top and settings at the bottom. Keep a text label for the inbox. Show the pending write notice only while a write lacks confirmation. Indent channels under projects. Show only the current subarea beneath its parent channel.
- **Channel header.** Keep the title and controls clear as messages fade under them. Show up to four active member avatars and the remaining count. Open the roster from the group and keep **添加 Bot** below the scrolling list. Ctrl+F or Cmd+F opens channel search in the right pane. Open the result in its source channel or subarea and let the user dismiss the highlight.
- **Subareas.** Open a searchable list below the header button. Lead with the title and latest message. Put participants and time second. A subarea fills the conversation pane by default. In split view, leave an 8px gap between conversations and round the exposed top corners. Each conversation keeps its own composer, draft, unread count and reading position.
- **Right pane.** Open on tasks. Give tasks, channel settings, sessions, project changes, experience and skills one row of icon tabs and one close button. Keep the width stable across tabs. Reuse the visible subarea composer when its task details open.

Keep the current message in view as the window narrows. These rules in [App.tsx](web/src/App.tsx) and [shell.css](web/src/shell/shell.css) apply together.

| Available width | Layout |
| --- | --- |
| Wide desktop | Give the project tree 14 to 15.5rem. The right pane normally starts at 340 to 440px, subject to available space. Chat takes the rest. |
| Below 86rem with a split subarea and the right pane open | Hide the project tree. Keep the channel, subarea and details visible. |
| Below 70rem with either additional pane open | Hide the tree. Restore it when only the conversation remains and space permits. |
| At least 44rem and below 64rem with all three content panes open | Stack the channel above the subarea on the left. Keep details on the right. |
| Below 56rem | Show the channel search icon. Also show it on touch devices and when the conversation is narrower than 500px. |
| Below 44rem | Show one page at a time. Open subareas full page and restore the split preference when space returns. |

Drag a [divider](web/src/shell/PaneDivider.tsx) or move it in 16px steps with the arrow keys. Double-click or press Enter to reset that pane. Remember the two widths separately. A temporary width constraint must preserve both preferences. Keep a stable inset inside scrolling lists. Align the composer with the message text even when an overlay scrollbar appears.

## Messages, questions and the composer

Center the [message stream and composer](web/src/features/chat/chat.css) in each pane. Cap both at 49rem. Align quotes, system notices and subarea entries with the left edge of the message text.

- **Group by speaker.** Place the 32px avatar, speaker name, graphical administrator mark and right-aligned time on one header row above the message body with `--speaker-gap` (12px) spacing below it. Give member speaker names a soft tint derived from their avatar color so they separate from body text without neon fatigue. Omit repeated names and avatars until the speaker changes or a date, unread marker, quote, system event or history gap breaks the group. Use a muted line for membership changes. Ordinary messages need no bubble or border.
- **Keep activity close to the composer.** Show the member, current action and visible target. Update streaming text in place. Put successful step summaries in message actions. Leave failures, unresolved results and pending questions visible below the reply. Open the [trace](web/src/features/trace/TraceDialog.tsx) for individual steps. Keep routine tool calls out of the message stream.
- **Answer in place.** Use the same [question form](web/src/features/inbox/QuestionCard.tsx) for options, consequences and free text wherever the question appears. Focus on one question at a time. A CLI permission request needs its own target, consequences and explicit choices to allow once (**仅允许本次**) or deny once (**拒绝本次**). Keep typed text if the request expires.
- **Keep two persistent actions.** The file menu on the left holds attachments, project files and past tasks. The send button on the right uses a dark arrow on a light background when enabled. Keep the quote preview to one line with a visible remove button.
- **Respect text input.** Type `@` to mention a member and `#` to reference a task. Enter sends and Shift+Enter inserts a line break. Choosing a suggestion or confirming an input method candidate takes priority over sending.
- **Contain overflow.** Wrap prose and long paths. Scroll code, wide tables and diffs within their own bounds. When someone scrolls up, hold their place and offer a way back to the latest message.

## Tasks, shared to-dos and the inbox

Keep only filtering and creation above the [task list](web/src/features/operations/tasks.tsx). Order groups by what the user needs to do next. Show items needing attention (**待你处理**), work in progress (**进行中**), queued work (**待开始**) and finished work (**已结束**). Hide empty groups. Show the first three finished items by default and all matches when filtering.

Place the task title opposite a 14px status mark. On the next line, place the creation time and task ID opposite the assignee’s avatar. Keep the full title and status accessible when the title truncates. Shift+F10 opens the task menu. In details, put the goal, owner and current question above activity. Group logs, changes, execution and worktree actions in the task menu.

A shared to-do records intent without starting work. Group it by progress. Once linked, show one task row and keep the original to-do title searchable. If submission starts work, say so on the button with **创建并开始**.

| [Task state](web/src/features/operations/task-status.ts) | [Status mark](web/src/features/operations/StatusMark.tsx) | Color |
| --- | --- | --- |
| Queued **待开始** | Dashed ring | Neutral |
| Running **进行中** or partial **部分完成** | Open ring or half circle | `--color-warning` |
| Awaiting an answer **等待你** | Exclamation point in a ring | `--color-attention` |
| Pause requested **已请求暂停** or paused **已暂停** | Pause bars in a dashed or solid ring | Attention while pending, neutral once confirmed |
| Blocked **已受阻** or failed **执行失败** | Minus or cross in a ring | `--color-danger` |
| Completed **已完成** or stopped **已停止** | Check or slash in a ring | `--color-success` for completed, neutral for stopped |

Pair each shape with an accessible name. Write the full state in the subarea header and task details. Keep the member's current run separate from task status. A reply can end while the task still needs a decision.

Open the [inbox](web/src/features/inbox/Inbox.tsx) as a popover from the project tree. Group items by project and source within unread messages (**未读消息**), mentions (**提及**), pending decisions (**待我处理**) and receipts (**已答回执**). In the channel task list, put pending questions in the first group and receipts at the bottom. Count unread messages separately. Marking a message as read leaves the question open.

Show only the latest confirmed receipt. Use **答复已保存** when the answer is stored, **答复已接收** when the matching run confirms receipt, and **工作已恢复** when that run shows evidence of further work. After a disconnect, keep the original request available for verification or retry.

## Members, settings and records

| View | Show first | Reveal on demand |
| --- | --- | --- |
| [Member profile](web/src/features/members/) | Keep the same avatar across the roster, messages and search. Show role, status, model and pending questions. | Edit agent settings from the profile or roster. Open member history in the right pane and individual runs in the log. |
| [Sessions](web/src/features/operations/Sessions.tsx) | Identify the member, runner and chat or task. Show context usage and token totals. Label estimates. | Offer a switcher for multiple sessions. Separate costs, usage details and compaction history. Keep recovery actions visible. |
| [Workspace settings](web/src/shell/AppShell.tsx) | Use a full-viewport settings view with a single return control at the top of the searchable left navigation rail, a fixed page title on the right and a scrolling body. Move navigation into a top switcher on narrow screens. | Show primary controls and current selection before paths, protocols and diagnostic details. |
| [Experience and skills](web/src/features/operations/library.tsx) | Identify the project or workspace, name and purpose. | Show the content, source and actions. Distinguish project skills from the workspace library. |
| [File changes](web/src/features/changes/) | Identify the task or project, file path, working copy and scope of changes. | Open a per-file diff with line numbers and addition or deletion signs. Distinguish local edits from merged changes. |
| [Workspace usage](web/src/features/usage/WorkspaceUsage.tsx) | Keep dates, active filters and totals together. Include days with zero usage. | Expand a record for model, input, output, cache usage and source. Distinguish a missing cost from zero. |
| [Run log and reconciliation](web/src/features/operations/runtime.tsx) | Show the member, run, action, outcome and time. | Show the original message, visible steps, errors and receipts. Resolve an unknown result against the original run. |

Align settings labels and explanations on the left, values and actions on the right. Put long fields on their own line. Keep field labels visible after typing. Separate destructive actions from routine saves. Name the affected object, consequences and recovery options.

## Interaction feedback

Follow the [interaction guide](web/src/ui/INTERACTIONS.md) for scrollbar navigation, hover timing, cascading menus, dense layouts, streaming text and entry animations.

- **Hover and selection.** Use `--color-hover` for rows and the subtler `--color-message-hover` for messages. Keep the current row identifiable after the pointer leaves. Reserve space for trailing actions. Make essential actions directly accessible on touchscreens.
- **Keyboard focus.** Follow the [base styles](web/src/styles.css). Use changes in background and text brightness without a blue glow. In workspace settings, change the color of the existing 1px text field border on focus. Keep the system outline in forced colors mode.
- **Icons.** Choose outline glyphs from [Icon](web/src/Icon.tsx). Use 14 to 16px glyphs inside roughly 28px targets in compact toolbars. Give icon buttons a Chinese `aria-label`. Use [useIconTips](web/src/ui/useIconTips.ts) for pointer and keyboard hints. Add `data-tip` for extra detail. Keep tips inside the viewport and omit duplicate native `title` hints.
- **Overlays.** Use the [context menu](web/src/ui/ContextMenu.tsx) for actions on one item. Anchor short lists to their trigger. Center longer forms. Escape clears the settings search or dismisses the innermost picker or dialog first. Keep one close action per layer and return focus to its trigger.
- **Progress.** Keep measured fills visible in reduced motion. Use a dashed outline for pending quota recovery. Switch to the recovery color only after confirmation. Show the trace playhead and running bar ends with solid lines. Keep the time grid visible while replaying.
- **Motion.** Use `--motion-fast` at 120ms for color feedback and `--motion-duration` at 160ms for disclosure indicators. Use `--motion-ease` for both. Update pane widths immediately. With reduced motion, show all available streaming text immediately, retain static status marks and remove transitions and rotation.

## Empty, loading and error states

Keep each state inside the region it describes. An empty list needs its header, filters and a short line of text. An unselected reading pane can center a muted outline icon and one sentence. Leave the remaining space empty. Remove welcome content as soon as the channel has messages.

| Situation | Response |
| --- | --- |
| No unread messages | Keep the inbox categories visible and show **暂无未读消息** in the list. |
| No matching tasks | Keep the query visible. Offer **查看全部** to clear the filter. |
| Initial load or refresh | Indicate which region is loading. Keep existing results, selection and reading position during refresh. |
| Missing history | Place **加载中间消息** in the gap. Remove it when the two ranges meet. |
| Connection lost | Show **连接中断，正在重连** while reconnecting. If a send lacks confirmation, keep the draft and attachments and offer to retry the original message. |
| Read failure or denied access | Explain what could not load and what the user can still do. Reserve empty states for successful reads. |

## Review checks

Exercise the scenarios affected by the change with realistic Chinese text, paths and member names.

1. **Reading density.** Compare an empty channel, a long reply and several speakers in quick succession. Check the left edge of messages, notices and subarea rows. A long task title must leave its status and time visible.
2. **Pane changes.** Open the channel, split subarea and details together. Try 1440px, 1200px, 900px and 390px widths, then widen again. Check separate drafts, reading positions, saved widths and full status labels. The page itself must not scroll horizontally.
3. **One answer.** Start an answer in the report subarea and continue in the inbox. Mark the message as read. The question stays open. Submit once and check the same receipt everywhere. A saved answer alone must never imply that work resumed.
4. **Input and focus.** Test icon hints, Shift+F10, pane resizing, Chinese input composition and Escape with the keyboard. Check that focus returns and candidate selection never submits. Repeat with reduced motion and forced colors. On touch, reach each essential action without hovering.
5. **Recovery.** Disconnect and reconnect. Verify the draft and receipt. Compare a failed read with a successful empty result.

The [token tests](web/src/tokens.test.ts) check dark surface ordering, text contrast, the radius ladder and corner-shape exemptions. The [tooltip tests](web/src/ui/useIconTips.test.tsx) cover hint behavior. Verify wrapping, pane widths and reading position in a browser.

## Visual references

Use the product screenshots on these pages. Look inside the application window and ignore the promotional backgrounds.

| Reference | Application in Agent Workspace |
| --- | --- |
| [Linear's sidebar and divider comparisons](https://linear.app/now/behind-the-latest-design-refresh) | Dim inactive navigation and soften dividing lines. Keep resize handles discoverable. |
| [My issues](https://linear.app/docs/my-issues) and [Search](https://linear.app/docs/search) | Use compact groups and fixed icon columns. Order tasks by attention needed and link results to the original message. |
| [Inbox](https://linear.app/docs/inbox) | Separate titles, previews and time by emphasis. Keep answers in a popover so the channel stays in view. |
| [Linear Agent](https://linear.app/docs/linear-agent) | Study the space between prose, action summaries and input. Keep multi-agent conversations in channels with optional side-by-side subareas. |
| [Display options](https://linear.app/docs/display-options) and [Issue templates](https://linear.app/docs/issue-templates) | Place short choices near their trigger. Align longer form fields and give the primary action a consistent location. |

[Cumora's DESIGN.md](https://github.com/yetone/cumora/blob/main/DESIGN.md) informed the organization by screen. The components, state distinctions and review scenarios here belong to Agent Workspace.
