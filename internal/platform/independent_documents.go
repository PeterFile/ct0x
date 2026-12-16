package platform

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const (
	independentDraft   = "independent_draft"
	independentPublish = "independent_publish"
)

func independentWake(reason string) bool {
	return reason == independentReply || reason == independentDraft || reason == independentPublish
}

var rootDocument = regexp.MustCompile(`根目录(?:下|里|中)?\s*(?:` + pairDivision + `)?` +
	`(?:写下|写出|(?:写|新建|创建)(?:一?[份个篇])?(?:建议|文档|意见|笔记|报告|总结|方案|说明|清单|看法|优化|改进))`)
var protectExisting = regexp.MustCompile(`(?:请)?(?:不要|不得|不能|禁止|勿|别|不)覆盖(?:现有|已有|原有)?(?:文件)?`)
var specifiedDocument = regexp.MustCompile(`同一|同个|同份|同名|统一|共用|共享|已有|现有|原有|追加|替换|更新|改写|修改|覆盖|命名|文件名|[./\\]|(?i:readme|changelog)`)

var deferredDocument = regexp.MustCompile(`(?:不(?:要|得|准|许|用|必|能|需|可)?|别|勿)\s*(?:直接|实际|真的|自动|立即|先|再|去|在|对|往|把|写|存|建|生成|新建|创建|保存|落盘|动|改|执行|提交)|` +
	`禁止|暂停|暂缓|取消|[只仅](?:在|需|限|给|发|用|展示|显示|把|做|回|提供|讨论|贴)|草稿|预览|` +
	`稍后|晚点|推迟|延后|以后|之后|过后|再(?:写|建|落盘|保存)|等我|等待|等到|待我|确认|批准|同意|审核|许可|通过后`)

func separateDocuments(text string) bool {
	body := text[len(pairAddress.FindString(text)):]
	directive := pairDirective.FindString(body)
	if !strings.Contains(directive, "根目录") || !rootDocument.MatchString(body) {
		return false
	}
	request := protectExisting.ReplaceAllString(body[len(directive):], "")
	return !specifiedDocument.MatchString(request) && !deferredDocument.MatchString(request)
}

type independentDocument struct {
	source   domain.ID
	filename string
}

func prepareIndependentDocument(r domain.Reader, job run, input *contextpack.Input, plan *preparedRun) error {
	req := &plan.request
	req.SingleUse = true
	trigger := input.Pending[0]
	if job.wakeup.Reason == independentDraft {
		req.SystemPrompt += " 两位成员并行起草。仅参考项目目录 " + strconv.Quote(req.CWD) +
			" 内允许读取的资料，不修改项目，不创建文件。独立撰写你自己的 Markdown 正文，只返回正文，不发进度、不等待另一人。下一轮由你单独写入。"
		req.CWD = ""
		plan.document.source = trigger.ID
		return nil
	}
	if !trigger.Background || trigger.SenderID != job.member.ID || trigger.ReplyToMessageID == "" {
		return domain.PreconditionFailed
	}
	source, err := r.Message(job.turn.Scope, trigger.ReplyToMessageID)
	if err != nil {
		return err
	}
	input.Pending = []domain.Message{source, trigger}
	plan.document.source = source.ID
	plan.document.filename = "建议-" + hash(string(source.ID) + ":" + string(job.member.ID))[:12] + ".md"
	if _, err := os.Lstat(filepath.Join(req.CWD, plan.document.filename)); !errors.Is(err, os.ErrNotExist) {
		return domain.Problem{Code: domain.Conflict, Message: "目标文件已存在或无法核实，未启动写入。"}
	}
	req.SystemPrompt += " 你已经完成自己的草稿。第一条是用户原话，第二条是你的文档正文。只用原生 CLI 在当前项目根目录独占新建 " + plan.document.filename +
		" 并写入该正文，不覆盖已有文件，不修改其他文件。仅在写入成功后简短答复文件名和核心观点。"
	return nil
}

func queueIndependentPublish(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, content string) error {
	p, err := policy(tx, turn.Scope)
	if err != nil {
		return err
	}
	activity, stopped, err := prepareRootBudgetChild(tx, events, turn, turn.MemberID, rootBudgetFollowup, p)
	if err != nil || stopped != "" {
		return err
	}
	source, err := tx.Message(turn.Scope, activity.RootMessageID)
	if err != nil {
		return err
	}
	draft := quotedMessage(turn.Scope, turn.MemberID, domain.SourceMember, content, source)
	draft.Background = true
	draft, err = tx.InsertMessage(draft)
	if err != nil {
		return err
	}
	delivery, err := enqueue(tx, events, draft, turn.MemberID, domain.Wakeup{Reason: independentPublish})
	if err != nil {
		return err
	}
	return bindRootBudgetDelivery(tx, activity, delivery)
}

func finishIndependentDocument(tx domain.Transaction, events *[]domain.Event, t *domain.Turn, plan preparedRun, changes domain.RunChanges) error {
	doc := plan.document
	receipt := t.Receipt
	content := receipt.Text
	receipt.Text = ""
	if t.CancelRequestedAt != nil {
		t.State, receipt.State = domain.RunAborted, domain.RunAborted
		return nil
	}
	if t.AcceptedAt != nil {
		if doc.filename == "" && validMessageInput(domain.MessageInput{Content: content}) {
			return queueIndependentPublish(tx, events, *t, content)
		}
		for _, file := range changes.Files {
			if file.Path != doc.filename || file.Type != "add" || file.Binary {
				continue
			}
			if file.Partial {
				info, err := os.Lstat(filepath.Join(plan.request.CWD, file.Path))
				if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
					break
				}
			}
			if file.Partial || file.Additions > 0 {
				receipt.Text = content
				if !strings.Contains(content, doc.filename) {
					receipt.Text = "已写入 " + doc.filename + "。" + content
				}
				return nil
			}
		}
	}
	t.State, receipt.State = domain.RunFailed, domain.RunFailed
	t.Reason = "未收到可用的文档草稿。"
	if doc.filename != "" {
		t.Reason = "未能核实新文档，请检查项目根目录中的 " + doc.filename + "。"
	}
	receipt.Reason = t.Reason
	return nil
}
