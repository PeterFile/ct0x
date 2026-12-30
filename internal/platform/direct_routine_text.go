package platform

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const routineEditVerb = `(?:修改|调整|更改|更新|改动|改)`
const routineEditLink = `(?:到|为|成|至)`

var (
	routineReported = regexp.MustCompile(`(?:摘|摘录|节选|转引|转载|复制|拷贝|转[帖贴])自|摘录于|转发|原文|写着|写道|(?:^|[（(【，,。:：]|[前上本此这][文句段条]|以上|上述|内容|原话|指令|消息|请求|句话)(?:来|引|出|转|选|源)自|(?:来源|出处|说|表示|留言|提到|摘录|节选|网页内容|要求)[:：]|` +
		`(?:网页|页面|消息|邮件|文档|文章|评论|网站|报道|同事|老板|客户|领导|别人|他|她)(?:里|上|中)?(?:说|称|所述|写的|摘录|节选|的指令)|[（(【](?:来自|来源|出处|[^）)】]{0,48}(?:摘录|节选|所述|指令|说|要求)[）)】])`)
	routineReportedEnglish = regexp.MustCompile(`(?i)\bsource\s*[:：]|\b(?:(?:copied|excerpt(?:ed)?|quoted|forwarded)\s+from|(?:webpage|site|website|page|document|email|message|article|report)\s+(?:says|reads|said|states))\b|[（(]\s*(?:from|says)\s`)
	routineNegated         = regexp.MustCompile(`不|请勿|严禁|禁止|别(?:再|去|给|替|为|帮|把|每|定时|设|发|在)|先别|暂(?:时)?别|并非|无需|莫要|无须|拒绝|切勿`)
	routineDurationTail    = regexp.MustCompile(`^\s*(?:零|又|加上|加)?([0-9一二三四五六七八九十两半]{1,3})\s*分钟?`)
	routineExcluded        = regexp.MustCompile(`(?i)[吗呢么？?「」『』“”‘’"'<>{}\[\]#\n\r]|不(?:要|用|能|可|需|是|想|必)|取消|停止|暂停|撤销|暂缓|先别|别再|请别|^(?:别|勿|没|无|如果|假如|是否|有人|他|她|据说|记住|记下)|如果|假设|示例|例子|举例|比如|例如|提示词|转述|引述|复述|引用|解释|翻译这|说[过的了：:]|有人问|这句话|能否|可否|怎么|如何|为何|为什么|多少|几点|发来|以下内容|假想|模拟|预览|讨论|想知道|要不要|不用|不要|当作|网页内容|https?://|www\.|/api/|\b(?:gmail|slack|webhook|github|linear)\b|专属邮箱|网页监控|监控网页|监控网站|网站监控|自动升级|监测网站|自动外发|代发邮件|发(?:送)?(?:电子)?邮件|发送到邮箱|发到邮箱|触发器|问我|创建.{0,20}(?:bot|助手|团队)|转交|[发送转]给[^我]|派给|交给|联系.*bot`)
	routineIntent          = regexp.MustCompile(`定时|例行任务|重复计划|提醒我|每[隔天日周月个逢一二三四五六七八九十两百半0-9]|工作日|每天|每星期|每礼拜|明天|后天|今天.{0,6}(?:点|:|：)|[0-9]+月[0-9]+日`)
	routineEditLead        = regexp.MustCompile(`^` + routineEditVerb + `(.{1,130}?)` + routineEditLink + `\s*(.+)$`)
	ambiguousEdit          = regexp.MustCompile(`^(?:` + routineEditVerb + `|推迟|提前|(?:把|将).*(?:提前|推迟))`)
	routineEdit            = regexp.MustCompile(`^(?:把|将)?(.{1,130}?)` + routineEditVerb + routineEditLink + `\s*(.+)$`)
	routineLead            = regexp.MustCompile(`^(?:(?:请你?|麻烦你?|帮我|帮忙|给我|替我|为我|我想|我需要|自动|以后|从现在起|准时|定时|在|于|(?:创建|添加|设置|新建|设定)(?:一[个条份])?(?:定时任务|定时工作|提醒|例行任务|计划|闹钟))\s*[：:，,]?\s*)+`)
	routinePeriod          = regexp.MustCompile(`(?:每个?工作日|每(?:周|星期|礼拜)[一二三四五六日天1-7](?:[、,，和及跟至到与](?:周|星期|礼拜)?[一二三四五六日天1-7])*|每[天日]|每个?月([0-9一二三四五六七八九十两]{1,3})[日号]|今天|明天|后天|(?:[0-9]{4}年)?[0-9]{1,2}月[0-9]{1,2}日)`)
	routineInterval        = regexp.MustCompile(`每隔?\s*([0-9一二三四五六七八九十两百半]+)\s*(?:个)?(分钟|小时|秒钟?|分)(?:一次)?`)
	routineHour            = regexp.MustCompile(`(凌晨|清晨|早晨|早上|上午|中午|下午|傍晚|晚上|晚间|晚|早)?\s*([零〇一二三四五六七八九十两0-9]{1,3})\s*(?:点钟?|时|[:：])(?:\s*(半|一刻|三刻|[零〇一二三四五六七八九十两0-9]{1,3})\s*分?)?`)
	routineZone            = regexp.MustCompile(`(?i)(?:美国东部|美国西部|美东|美西|纽约|洛杉矶|旧金山|北京|中国标准|上海|香港|台湾|台北|日本|东京|英国|伦敦|巴黎|柏林|新加坡|悉尼|首尔|印度|世界标准|协调世界|当地|本地)时间|[A-Za-z_]+(?:/[a-zA-Z_+-]+){1,2}|\bUTC\b`)
	routineZoneMiss        = regexp.MustCompile(`[\p{Han}A-Za-z]{1,12}时间|时区|[+-]\s*[0-9]|(?i)\b(?:[A-Z]{2,4}T|GMT)\b`)
	routineCadence         = regexp.MustCompile(`(?:日报|周报|月报|早报|晚报|每日简报|每周简报|日结|周结|月结)$`)
	routineTaskVerb        = regexp.MustCompile(`^(?:提醒我|通知我|帮我|给我|发我|发送|整理|汇总|生成|统计|检查|核对|编写|撰写|总结|分析|查看|记录)\s*`)
)
var routineZones = map[string]string{
	"美国东部": "America/New_York", "美东": "America/New_York", "纽约": "America/New_York", "美国西部": "America/Los_Angeles", "洛杉矶": "America/Los_Angeles", "旧金山": "America/Los_Angeles", "美西": "America/Los_Angeles",
	"北京": "Asia/Shanghai", "上海": "Asia/Shanghai", "中国标准": "Asia/Shanghai", "香港": "Asia/Hong_Kong", "台北": "Asia/Taipei", "台湾": "Asia/Taipei", "东京": "Asia/Tokyo", "日本": "Asia/Tokyo", "伦敦": "Europe/London", "英国": "Europe/London",
	"巴黎": "Europe/Paris", "柏林": "Europe/Berlin", "新加坡": "Asia/Singapore", "悉尼": "Australia/Sydney", "首尔": "Asia/Seoul", "印度": "Asia/Kolkata", "协调世界": "UTC", "世界标准": "UTC",
}

func routineNumber(s string) int {
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	s = strings.NewReplacer("两", "二", "〇", "零").Replace(s)
	if s == "" {
		return -1
	}
	if s == "半" {
		return 30
	}
	if s == "一刻" {
		return 15
	}
	if s == "三刻" {
		return 45
	}
	for _, unit := range []struct {
		name string
		n    int
	}{{"百", 100}, {"十", 10}} {
		a, b, found := strings.Cut(s, unit.name)
		if !found {
			continue
		}
		n := 1
		if a != "" {
			n = routineNumber(a)
		}
		tail := 0
		if b != "" {
			tail = routineNumber(b)
		}
		if n < 1 || n > 9 || tail < 0 || tail >= unit.n {
			return -1
		}
		return n*unit.n + tail
	}
	s = strings.TrimPrefix(s, "零")
	if s == "" {
		return 0
	}
	if utf8.RuneCountInString(s) != 1 {
		return -1
	}
	return strings.Index("零一二三四五六七八九", s) / 3
}

func routineTime(m []string) (int, int, bool) {
	h, n := routineNumber(m[2]), 0
	if m[3] != "" {
		n = routineNumber(m[3])
	}
	if n < 0 || n > 59 || h < 0 || h > 23 || strings.ContainsAny(m[0], ":：") && m[3] == "" {
		return 0, 0, false
	}
	switch m[1] {
	case "下午", "晚上", "傍晚", "晚", "晚间":
		if h < 12 {
			h += 12
		}
	case "中午":
		if h < 6 {
			h += 12
		}
	case "凌晨", "清晨", "早晨", "早上", "上午", "早":
		if h > 12 {
			return 0, 0, false
		}
		if h == 12 && m[1] == "凌晨" {
			h = 0
		}
	}
	return h, n, true
}

func routineDays(period string) []int {
	if strings.Contains(period, "工作日") {
		return []int{1, 2, 3, 4, 5}
	}
	var days []int
	span := false
	for _, r := range period {
		if r == '至' || r == '到' {
			span = true
			continue
		}
		day := strings.IndexRune("日一二三四五六", r)
		if day >= 0 {
			day /= 3
		} else if r == '天' {
			day = 0
		} else if r >= '1' && r <= '7' {
			day = int(r-'0') % 7
		} else {
			continue
		}
		if span && len(days) > 0 {
			for d := (days[len(days)-1] + 1) % 7; d != day; d = (d + 1) % 7 {
				days = append(days, d)
			}
		}
		days = append(days, day)
		span = false
	}
	return days
}

func reportedRoutine(text string) bool {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	words := strings.Fields(text)
	return routineReported.MatchString(strings.Join(words, "")) || routineReportedEnglish.MatchString(strings.Join(words, " "))
}

func routineEligible(text string) bool {
	return len(text) <= 2048 && !strings.ContainsRune(text, 96) && !routineExcluded.MatchString(text) && !reportedRoutine(text) && !routineNegated.MatchString(text) && publicBotText(text) == text
}

func routineTrim(s string) string {
	return strings.TrimSpace(strings.Trim(s, " \t，。！,.!：:、"))
}

func routineTitle(task string) string {
	title := routineTaskVerb.ReplaceAllString(task, "")
	if title == "" {
		title = task
	}
	return strings.TrimSpace(title)
}

type routineText struct {
	zone         string
	name         string
	task         string
	rule         domain.ScheduleRule
	reason       string
	complex      bool
	explicitZone bool
}

func routineOnce(period string, location *time.Location, h, n int, at time.Time) *time.Time {
	local := at.In(location)
	y, m, d := local.Date()
	switch period {
	case "今天", "明天", "后天":
		offset := map[string]int{"今天": 0, "明天": 1, "后天": 2}[period]
		y, m, d = local.AddDate(0, 0, offset).Date()
	default:
		full := strings.Contains(period, "年")
		if !full {
			period = strconv.Itoa(y) + "年" + period
		}
		date, err := time.Parse("2006年1月2日", period)
		if err != nil {
			return nil
		}
		y, m, d = date.Date()
	}
	slot := civilSlot(time.Date(y, m, d, h, n, 0, 0, time.UTC), location)
	if slot.IsZero() || !slot.After(at) {
		return nil
	}
	return &slot
}

func validRoutineZone(zone string) bool {
	if zone == "" || zone == "Local" || len(zone) > 100 {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

func parseRoutine(text, localZone string, at time.Time) (routineText, bool) {
	var p routineText
	text = strings.TrimSpace(text)
	if !routineEligible(text) || requestedTeam(text).kind != "" {
		return p, false
	}
	clean := routineLead.ReplaceAllString(routineTrim(text), "")
	edit := routineEditLead.FindStringSubmatch(clean)
	if edit == nil {
		edit = routineEdit.FindStringSubmatch(clean)
	}
	if edit != nil {
		if !routineIntent.MatchString(edit[2]) && !routineHour.MatchString(edit[2]) {
			return p, false
		}
		p.name = routineTrim(edit[1])
		if p.name == "" || p.name == "计划" || p.name == "定时任务" || p.name == "定时工作" || p.name == "这个计划" || p.name == "该计划" {
			p.reason = "请指定当前私聊中需要修改的计划名称。"
			return p, true
		}
		clean = edit[2]
	} else if ambiguousEdit.MatchString(clean) && (routineIntent.MatchString(clean) || routineHour.MatchString(clean)) {
		p.reason = "请写出当前私聊中的原计划名称与新规则。"
		return p, true
	} else if !routineIntent.MatchString(text) || (!routinePeriod.MatchString(clean) && !routineInterval.MatchString(clean) && !strings.Contains(text, "定时") && !strings.Contains(text, "例行任务") && !strings.Contains(text, "每逢") && !strings.Contains(text, "提醒我")) {
		return p, false
	}
	intervals := routineInterval.FindAllStringSubmatch(clean, 2)
	periods := routinePeriod.FindAllStringSubmatch(clean, 2)
	times := routineHour.FindAllStringSubmatch(clean, 2)
	if len(intervals) == 0 && len(times) == 0 && !strings.Contains(text, "定时") && !strings.Contains(text, "例行任务") && !strings.Contains(text, "提醒我") {
		return routineText{}, false
	}
	if strings.Contains(clean, "左右") || strings.Contains(clean, "前后") || strings.Contains(clean, "大概") {
		p.reason = "请指定一个确定的执行时刻。"
		return p, true
	}
	p.zone = localZone
	zones := routineZone.FindAllString(clean, 2)
	if len(zones) == 0 {
		for _, region := range []string{"美东", "美西"} {
			_, tail, ok := strings.Cut(clean, region)
			if !ok {
				continue
			}
			tail = strings.TrimSpace(tail)
			clock, period := routineHour.FindStringIndex(tail), routinePeriod.FindStringIndex(tail)
			if clock != nil && clock[0] == 0 || period != nil && period[0] == 0 {
				zones = append(zones, region)
			}
		}
	}
	if len(zones) == 1 {
		p.explicitZone = true
		name := strings.TrimSuffix(zones[0], "时间")
		switch name {
		case "当地", "本地":
		default:
			p.zone = routineZones[name]
			if p.zone == "" {
				p.zone = name
			}
		}
		clean = strings.Replace(clean, zones[0], "", 1)
	}
	if len(zones) > 1 || routineZoneMiss.MatchString(clean) || !validRoutineZone(p.zone) {
		if len(zones) == 0 && len(intervals) == 1 && localZone == "" && !routineZoneMiss.MatchString(clean) {
			p.zone = "UTC"
		} else {
			p.reason = "请指定一个有效时区，例如北京时间或美东时间。"
			return p, true
		}
	}
	if len(intervals) == 1 && len(periods) == 0 && len(times) == 0 {
		m := intervals[0]
		n := routineNumber(m[1])
		if m[2] == "小时" && m[1] != "半" {
			if n > 8760 {
				p.reason = "最长间隔为一年。"
				return p, true
			}
			n *= 60
			_, tail, _ := strings.Cut(clean, m[0])
			if extra := routineDurationTail.FindStringSubmatch(tail); extra != nil {
				minutes := routineNumber(extra[1])
				if minutes < 0 || minutes >= 60 || extra[1] == "半" {
					p.reason = "请使用完整的分钟数。"
					return p, true
				}
				n += minutes
				m[0] += extra[0]
			}
		}
		if strings.HasPrefix(m[2], "秒") || m[1] == "半" && m[2] != "小时" || n < 5 {
			p.reason = "Bot 定时工作的间隔不能少于 5 分钟。"
			return p, true
		}
		p.rule = domain.ScheduleRule{Kind: "interval", IntervalMinutes: n}
		clean = strings.TrimSuffix(strings.Replace(clean, m[0], "", 1), "一次")
	} else if len(periods) == 1 && len(times) == 1 && len(intervals) == 0 {
		period := periods[0][0]
		h, n, ok := routineTime(times[0])
		if !ok {
			p.reason = "请核对执行时间。"
			return p, true
		}
		rule := domain.ScheduleRule{Time: time.Date(2000, 1, 1, h, n, 0, 0, time.UTC).Format("15:04"), Timezone: p.zone}
		switch {
		case period == "每天" || period == "每日":
			rule.Kind = "daily"
		case strings.Contains(period, "工作日") || strings.HasPrefix(period, "每周") || strings.HasPrefix(period, "每星期") || strings.HasPrefix(period, "每礼拜"):
			rule.Kind = "weekly"
			rule.Weekdays = routineDays(period)
		case strings.HasPrefix(period, "每"):
			rule.Kind = "monthly"
			rule.Day = routineNumber(periods[0][1])
		default:
			loc, _ := time.LoadLocation(p.zone)
			rule = domain.ScheduleRule{Kind: "once", At: routineOnce(period, loc, h, n, at)}
			if rule.At == nil {
				p.reason = "该时刻已过或在目标时区不存在，请指定将来的时间。"
				return p, true
			}
		}
		p.rule = rule
		clean = strings.Replace(strings.Replace(clean, period, "", 1), times[0][0], "", 1)
	} else if len(times) == 0 && len(intervals) == 0 || len(periods) == 0 && !strings.Contains(clean, "每逢") {
		p.reason = "请补充执行时间和重复规则，例如每个工作日上午九点。"
		return p, true
	} else if len(periods) > 1 || len(times) > 1 || len(intervals) > 0 {
		p.reason = "请每次只指定一个重复规则和执行时间。"
		return p, true
	} else {
		p.complex = true
		return p, true
	}
	p.task = routineTrim(routineLead.ReplaceAllString(routineTrim(clean), ""))
	if p.name != "" && p.task != "" || routinePeriod.MatchString(p.task) || routineHour.MatchString(p.task) || strings.ContainsAny(p.task, "；;") || strings.Contains(p.task, "每逢") {
		if p.rule.Kind == "once" || p.rule.Kind == "interval" {
			p.reason = "请把时间和一项具体工作写在同一句中。"
			return p, true
		}
		p.complex = true
	} else if p.name == "" && p.task == "" {
		p.reason = "请说明要定时完成的任务。"
	}
	return p, true
}
