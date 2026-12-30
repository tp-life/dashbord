// 公开分享用例组合学习模块已有的六种内容端口。不连接宿主其他业务数据，也不借分享文件获得读取外部原件的许可。
package application

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
)

// ShareRepository 在同一学习事务内提供原生保护点、导入记录和公开值。跨类别确认必须使用同一个仓储实例。
type ShareRepository interface {
	SubjectRepository
	LibraryRepository
	MaterialExchangeRepository
	CardExchangeRepository
	RouteExchangeRepository
	// PublicCards 无参数，返回可公开的普通卡面或读取错误。
	PublicCards() ([]domain.PortableCard, error)
	// ShareReceipts 接收保护点编号，空串读取全部。返回不可变记录或读取错误。
	ShareReceipts(string) ([]domain.ShareReceipt, error)
	// AppendShare 接收已核对的批次或撤销回执，返回插入或同步登记错误。
	AppendShare(domain.ShareReceipt) error
}

// ShareSources 接收本人仓储和已核对训练状态，返回可主动选择的当前版本或读取错误。只保留公开字段，排除历史分支、归档和面试。
func ShareSources(repo ShareRepository, b domain.DrillBoard) ([]domain.ShareItem, error) {
	var out []domain.ShareItem
	seen := map[string]bool{}
	// add 接收公开值并按其摘要去重，无返回值。相同内容的原件不必暴露两个私有编号。
	add := func(i domain.ShareItem) {
		v := i.Identified()
		if !seen[v.Key] {
			out = append(out, v)
			seen[v.Key] = true
		}
	}
	library, err := repo.LibraryRows("")
	if err != nil {
		return nil, err
	}
	parents := map[string]bool{}
	for _, e := range library {
		if e.Action == "save" {
			parents[e.Parent] = true
		}
	}
	for _, e := range library {
		if e.Action == "save" && !e.Private() && !e.Archived && !parents[e.ID] {
			add(domain.ShareItem{Kind: "library", Library: e.Content})
		}
	}
	editions, err := repo.SubjectRows("")
	if err != nil {
		return nil, err
	}
	parents = map[string]bool{}
	for _, e := range editions {
		parents[e.Parent] = true
	}
	for _, e := range editions {
		if !e.Archived && !parents[e.ID] {
			add(domain.ShareItem{Kind: "subject", Subject: &e.Plan})
		}
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return nil, err
	}
	for _, g := range goals {
		if g.Goal.Status == "trashed" || len(g.Conflicts) > 0 {
			continue
		}
		route := domain.PublicRouteOf(g.Goal)
		add(domain.ShareItem{Kind: "route", Route: &route})
	}
	revisions, err := repo.MaterialRevisions("")
	if err != nil {
		return nil, err
	}
	states, err := domain.MaterialHistory(revisions)
	if err != nil {
		return nil, err
	}
	for _, s := range states {
		if s.Status != "active" {
			continue
		}
		v := s.PublicEntry(false)
		add(domain.ShareItem{Kind: "material", Material: &v})
	}
	cards, err := repo.PublicCards()
	if err != nil {
		return nil, err
	}
	for _, v := range cards {
		add(domain.ShareItem{Kind: "card", Card: &v})
	}
	for _, q := range b.Catalog {
		// 专业来源生成的变式可能携带私人材料，只开放用户直接维护的普通题及公开示例。
		if q.Variation == nil && !b.Events[q.ID].FromTemplate {
			add(domain.ShareItem{Kind: "exercise", Exercise: &q.Exercise})
		}
	}
	return out, nil
}

// ShareExport 接收同一快照中的可用源和逐项选择的指纹，返回经范围核验的纯文本文件或失效错误，绝不使用客户端自报正文。
func ShareExport(sources []domain.ShareItem, keys []string) (domain.SharePack, error) {
	index := map[string]domain.ShareItem{}
	for _, s := range sources {
		index[s.Key] = s
	}
	var items []domain.ShareItem
	for _, key := range keys {
		i, ok := index[key]
		if !ok {
			return domain.SharePack{}, domain.ExchangeIssue("已选内容已修订、归档或不再开放，请刷新后重选")
		}
		items = append(items, i)
	}
	p := domain.NewSharePack(items)
	return p, p.Check()
}

// ShareImport 保留接收方选择及文件摘要。确认时重读本地候选，并在同一事务中生成所有子保护点。
type ShareImport struct {
	Pack    domain.SharePack
	Deck    string
	Choices []domain.ShareChoice
	Token   string
}

// ShareResult 是预检或确认结果。回执不保存正文，重复提交只返回已有的保护点，不重放已撤销操作。
type ShareResult struct {
	Review   *domain.ShareReview  `json:"review,omitempty"`
	Receipt  *domain.ShareReceipt `json:"receipt,omitempty"`
	Replayed bool                 `json:"replayed,omitempty"`
}

// ReviewShare 接收调用方事务仓储、原文件和分组，返回同一快照的预览或错误。缺少接收牌组只阻止卡片，不影响其余五类。
func ReviewShare(repo ShareRepository, in ShareImport, parts domain.ShareParts) (domain.ShareReview, error) {
	var m domain.ShareMatches
	var empty domain.ShareReview
	var err error
	if m.Library, err = repo.LibraryRows(""); err != nil {
		return empty, err
	}
	if m.Subjects, err = repo.SubjectRows(""); err != nil {
		return empty, err
	}
	if len(parts.Routes) > 0 {
		goals, e := repo.StudyGoals()
		if e != nil {
			return empty, e
		}
		m.Routes = domain.InspectRoutes(parts.Routes, goals)
	}
	if len(parts.Cards) > 0 && in.Deck != "" {
		v, e := ExchangeCards(repo, "preview", in.Deck, "", "", parts.Cards, nil)
		if e != nil {
			return empty, e
		}
		m.Cards = *v.Preview
	}
	if len(parts.Materials) > 0 {
		v, e := ExchangeMaterials(repo, "preview", parts.Materials, nil, nil, "", "")
		if e != nil {
			return empty, e
		}
		m.Materials = *v.Preview
	}
	if len(parts.Exercises) > 0 {
		b, e := repo.DrillBoard()
		if e != nil {
			return empty, e
		}
		m.Exercises, e = b.InspectPack(domain.ExercisePack{Format: "practice.exercises.v1", Items: parts.Exercises}, packID)
		if e != nil {
			return empty, e
		}
	}
	return in.Pack.Review(m, in.Deck), nil
}

// ImportShare 接收已开启的工作单元、文件与决定、是否确认及当前时刻，返回预览或成功回执。任一失败均由事务调用方回滚。
// 预览和确认各自核对考试状态。重试先匹配原请求，防止已经成功的导入被误判为刚出现的重名冲突。
func ImportShare(repo ShareRepository, in ShareImport, commit bool, now time.Time) (ShareResult, error) {
	var zero ShareResult
	if err := in.Pack.Check(); err != nil {
		return zero, err
	}
	board, err := repo.DrillBoard()
	if err != nil {
		return zero, err
	}
	if board.CheckTopicAccess(now) != nil {
		return zero, domain.ExchangeIssue("考试中或训练数据不完整，分享暂时关闭")
	}
	id := domain.ShareRequestID(in.Pack.Checksum+"/"+in.Deck+"/"+in.Token, in.Choices)
	if commit {
		receipts, e := repo.ShareReceipts("")
		if e != nil {
			return zero, e
		}
		for _, r := range receipts {
			if r.Request == id {
				return ShareResult{Receipt: &r, Replayed: true}, nil
			}
		}
	}
	parts := in.Pack.Split()
	view, err := ReviewShare(repo, in, parts)
	if err != nil {
		return zero, err
	}
	if !commit {
		return ShareResult{Review: &view}, nil
	}
	plan, err := view.Decide(in.Pack, in.Choices, in.Token)
	if err != nil {
		return zero, err
	}
	receipt := domain.ShareReceipt{Request: id, Count: plan.Count}
	// protect 接收子保护点类别和编号，无返回值。仅记录本次真实创建的批次，不把旧用户记录纳入撤销范围。
	protect := func(kind, key string) { receipt.Refs = append(receipt.Refs, domain.ShareRef{Kind: kind, ID: key}) }
	if plan.SaveRoutes {
		goals, e := repo.StudyGoals()
		if e != nil {
			return zero, e
		}
		rows, repeated, e := domain.NewRoutePack(parts.Routes).ImportRoutes(plan.Routes, goals)
		if e != nil {
			return zero, e
		}
		if repeated > 0 {
			return zero, domain.ExchangeIssue("路线已有保护点，请重新预检")
		}
		for n, r := range rows {
			if e = repo.AppendRouteRevision(r); e != nil {
				return zero, domain.ExchangeIssue(fmt.Sprintf("第 %d 条所选路线写入失败，整包已回滚", n+1))
			}
			protect("route", r.ID)
		}
	}
	if len(plan.Materials) > 0 {
		result, e := ExchangeMaterials(repo, "import", parts.Materials, nil, plan.Materials, view.MaterialDigest, "")
		if e != nil {
			return zero, fmt.Errorf("书目导入失败：%w", e)
		}
		if result.Replayed {
			return zero, domain.ExchangeIssue("书目已经导入，请重新预检")
		}
		protect("material", result.ID)
	}
	if len(plan.Cards) > 0 {
		result, e := ExchangeCards(repo, "import", in.Deck, view.CardDigest, "", parts.Cards, plan.Cards)
		if e != nil {
			return zero, fmt.Errorf("卡片导入失败：%w", e)
		}
		if result.Replayed {
			return zero, domain.ExchangeIssue("卡片已经导入，请重新预检")
		}
		protect("card", result.ID)
	}
	if len(plan.Exercises) > 0 {
		req := PackRequest{Pack: domain.ExercisePack{Format: "practice.exercises.v1", Items: parts.Exercises}}
		for _, r := range view.Rows {
			if r.Kind == "exercise" && slices.Contains(plan.Exercises, r.Index) {
				req.Choices = append(req.Choices, PackChoice{Row: r.Index + 1, Status: r.Status})
			}
		}
		result, e := ImportExercises(repo, req)
		if e != nil {
			return zero, e
		}
		if len(result.Added) != len(plan.Exercises) {
			return zero, domain.ExchangeIssue("训练题已变化，请重新预检")
		}
		protect("exercise", result.Batch)
	}
	// 模板与内容库只新增不可变根，旧版本天然保留。固定时间和操作号保证两端离线导入相同内容时不会分裂为多个副本。
	for _, i := range plan.Copies {
		key := domain.ShareRoot(i.Kind, i.Key)
		if i.Library != nil {
			e, issue := domain.NewLibraryEvent(domain.LibraryInput{ID: key, Action: "save", Content: i.Library}, domain.LibraryEvent{}, domain.ImportedAt)
			if issue != nil {
				return zero, issue
			}
			err = repo.AppendLibrary(e)
		} else {
			err = repo.AppendSubject(domain.SubjectEdition{ID: key, Root: key, Seq: 1, At: domain.ImportedAt, Plan: *i.Subject})
		}
		if err != nil {
			return zero, domain.ExchangeIssue("无法保存「" + strings.TrimSpace(i.Title()) + "」，本批已回滚")
		}
		protect(i.Kind, key)
	}
	receipt = receipt.Sealed()
	if err = repo.AppendShare(receipt); err != nil {
		return zero, err
	}
	return ShareResult{Receipt: &receipt}, nil
}
