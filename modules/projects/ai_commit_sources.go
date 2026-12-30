// 项目助手的提交来源只使用已绑定工作树的本机可达历史。读取在数据库快照之外执行，候选与选择不落库、不同步。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/disclosure"
)

// assistantCommitChoice 绑定浏览器所见的提交和授权版本。没有路径、引用表达式、任意标题或外部仓库参数。
type assistantCommitChoice struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Revision string    `json:"revision"`
}

// assistantCommitItem 只为选择器补充本机过滤后的标题，问答请求不采信客户端回填的标题。
type assistantCommitItem struct {
	assistantCommitChoice
	Title string `json:"title"`
}

// commitAccess 只在请求内核对项目和任务的绑定。版本还会绑定实际根目录和 HEAD，禁止跨项目或跨任务重用。
type commitAccess struct {
	directory string
	version   string
	work      board.Work
}

// assistantCommitAccess 接收 ctx（限时上下文）、project（项目标识）和 task（可选任务标识）。
// 返回授权范围或统一不可用错误。单条只读查询同时核对项目和任务，无需持锁等待 Git，缺失目标不得降级为项目范围。
func (s *Store) assistantCommitAccess(ctx context.Context, project, task string) (commitAccess, error) {
	var a commitAccess
	var updated time.Time
	var taskUpdated sql.NullTime
	var policy, deliveries, development string
	err := s.db.QueryRowContext(ctx, `SELECT p.local_dir,p.updated_at,p.ai_policy,t.updated_at,
 coalesce(json_extract(t.work_json,'$.deliveries'),'{}'),coalesce(json_extract(t.work_json,'$.development'),'{}')
 FROM projects_live_items p LEFT JOIN projects_live_tasks t ON t.project_id=p.id AND t.id=?2
 WHERE p.id=?1 AND p.archived=0 AND (?2='' OR t.id IS NOT NULL)`, project, task).Scan(&a.directory, &updated, &policy, &taskUpdated, &deliveries, &development)
	if err != nil || !disclosure.Reviewable(policy) || a.directory == "" ||
		json.Unmarshal([]byte(deliveries), &a.work.Deliveries) != nil || json.Unmarshal([]byte(development), &a.work.Development) != nil {
		return commitAccess{}, errAIContext
	}
	// 绑定当前停止代次。停止后即使任务未改，旧窗口也必须重新挑选本次来源。
	a.version = timelineHash([]any{"assistant-commits/v1", project, task, updated, taskUpdated, policy, a.directory, deliveries, development, s.aiRuns.generation(project)})
	if a.version == "" {
		return commitAccess{}, errAIContext
	}
	return a, nil
}

// assistantCommitRoot 接收 ctx（限时上下文）和 directory（项目本机绑定），返回真实根目录、完整 HEAD 或范围错误。
// 普通子目录不能隐式扩大到上级仓库。禁用替换对象，选择、预览和引用使用同一份真实提交。
func assistantCommitRoot(ctx context.Context, directory string) (string, string, error) {
	path := expandHome(directory)
	if !filepath.IsAbs(path) {
		return "", "", errAIContext
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", errAIContext
	}
	rawRoot, err := readAIGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", errAIContext
	}
	root, err := filepath.EvalSymlinks(strings.TrimSuffix(string(rawRoot), "\n"))
	if err != nil || dir != root {
		return "", "", errAIContext
	}
	raw, err := readAIGit(ctx, dir, "--no-replace-objects", "rev-parse", "--verify", "HEAD^{commit}")
	head := strings.TrimSpace(string(raw))
	if err != nil || !assistantObjectID(head) {
		return "", "", errAIContext
	}
	return dir, head, nil
}

// assistantObjectID 接收 id（Git 返回的对象名），返回是否为完整十六进制提交标识。无异常，不接受短名或表达式。
func assistantObjectID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && validSHA(id) == nil
}

// assistantGitEvidence 保存同一仓库快照下的勾选或候选结果。只取 README 时不扫描历史，文件清单与源码选段分开返回。
type assistantGitEvidence struct {
	items    []assistantCommitItem
	revision string
	more     bool
	readme   *assistantSource
	files    []assistantFile
	excerpt  *assistantSource
}

// assistantGitSources 接收 ctx（请求上下文）、project（项目）、in（本轮会话的资料选择）和 listFiles（仅读取文件候选）。
// 返回已核对的资料与授权版本，范围变化或超时统一拒绝。仓库读取登记为可停止操作，避免撤销后继续启动后续 Git 进程。
func (s *Store) assistantGitSources(ctx context.Context, project string, in assistantInput, listFiles bool) (assistantGitEvidence, error) {
	task, selected, selection := in.TaskID, in.Commits, in.Readme
	if (listFiles || in.Code != nil) && len(selected) == 0 {
		return assistantGitEvidence{}, errAIContext
	}
	reading, release := s.aiRuns.register(ctx, project)
	defer release()
	limited, cancel := context.WithTimeout(reading, 5*time.Second)
	defer cancel()
	a, err := s.assistantCommitAccess(limited, project, task)
	if err != nil {
		return assistantGitEvidence{}, errAIContext
	}
	dir, head, err := assistantCommitRoot(limited, a.directory)
	if err != nil {
		return assistantGitEvidence{}, errAIContext
	}
	var evidence assistantGitEvidence
	if len(selected) > 0 || selection == nil {
		evidence.items, evidence.revision, evidence.more, err = readAssistantHistory(limited, a, dir, head, task, selected)
		if err != nil {
			return assistantGitEvidence{}, errAIContext
		}
	}
	if listFiles || in.Code != nil {
		// 先按任务关联及本机历史验明提交，再读取其变更路径。对勾选文件的核对与摘要取材共用同一授权快照。
		evidence.files, evidence.excerpt, err = assistantFileEvidence(limited, dir, evidence.items, in.Code)
		if err != nil {
			return assistantGitEvidence{}, errAIContext
		}
		if in.Code != nil {
			evidence.revision = timelineHash([]any{"assistant-code/v1", evidence.revision, *in.Code})
		}
	}
	if selection != nil {
		source, err := readAssistantReadme(limited, dir, head, *selection)
		if err != nil {
			return assistantGitEvidence{}, errAIContext
		}
		evidence.readme = &source
		// 行号也参与一次性确认。即使短文档使两次选择显示同样摘录，变更选择也必须重新预览。
		evidence.revision = timelineHash([]any{a.version, dir, head, evidence.revision, *selection})
	}
	// Git 与 SQLite 不共享事务，返回前重新核对真实目录、起点、授权及任务版本。范围漂移时不返回旧标题或数量。
	current, tip, err := assistantCommitRoot(limited, a.directory)
	if err != nil || current != dir || tip != head {
		return assistantGitEvidence{}, errAIContext
	}
	latest, err := s.assistantCommitAccess(limited, project, task)
	if err != nil || latest.version != a.version || limited.Err() != nil {
		return assistantGitEvidence{}, errAIContext
	}
	return evidence, nil
}

// readAssistantHistory 接收 limited（限时上下文）、a（任务权限）、dir、head（本机仓库快照）、task（任务标识）及 selected（提交选择）。
// 返回有序安全摘要、授权版本、是否存在更早历史及统一错误。浏览器不能通过提交标识指定任意 Git 对象。
func readAssistantHistory(limited context.Context, a commitAccess, dir, head, task string, selected []assistantCommitChoice) ([]assistantCommitItem, string, bool, error) {
	// 先读取对象名，再对任务逐个核对人工关联或已采纳交付。任务会话不读取无关提交的标题。
	raw, err := readAIGit(limited, dir, "--no-replace-objects", "rev-list", "--max-count=501", head, "--")
	ids := strings.Fields(string(raw))
	if err != nil || len(ids) == 0 || ids[0] != head || len(ids) > 501 {
		return nil, "", false, errAIContext
	}
	// 任务没有权限推断未关联历史的数量，窗口上限由选择器固定说明。
	more := task == "" && len(ids) > 500
	revision := timelineHash([]any{a.version, dir, head, ids})
	wanted := map[string]time.Time{}
	for _, choice := range selected {
		if _, dup := wanted[choice.ID]; dup || choice.Revision != revision || choice.At.IsZero() || !assistantObjectID(choice.ID) {
			return nil, "", false, errAIContext
		}
		wanted[choice.ID] = choice.At
	}
	var order []string
	for _, id := range ids[:min(500, len(ids))] {
		if !assistantObjectID(id) {
			return nil, "", false, errAIContext
		}
		if _, ok := wanted[id]; len(selected) > 0 && !ok {
			continue
		}
		if task != "" && !a.work.HasCommitEvidence(id) {
			continue
		}
		order = append(order, id)
	}
	// 历史顺序仅用于筛选，实际预览和引用按用户勾选顺序排列。缺少任一项时不能静默缩小范围。
	if len(selected) > 0 {
		if len(order) != len(selected) {
			return nil, "", false, errAIContext
		}
		order = order[:0]
		for _, item := range selected {
			order = append(order, item.ID)
		}
	}
	titles, err := readAssistantSubjects(limited, dir, order)
	if err != nil {
		return nil, "", false, errAIContext
	}
	hits := []assistantCommitItem{}
	for _, id := range order {
		item, ok := titles[id]
		if len(selected) > 0 && (!ok || !item.At.Equal(wanted[id])) {
			return nil, "", false, errAIContext
		}
		if ok {
			item.Revision = revision
			hits = append(hits, item)
		}
	}
	return hits, revision, more, nil
}

// readAssistantSubjects 接收 ctx（限时上下文）、dir（已授权仓库）及 ids（已核实完整提交列表），返回安全标题索引或读取错误。
// 禁止补丁、签名与附注，固定输出仅含对象名、提交时间和标题。按批限制参数长度，空列表不调用 Git，避免默认读取 HEAD。
func readAssistantSubjects(ctx context.Context, dir string, ids []string) (map[string]assistantCommitItem, error) {
	result := map[string]assistantCommitItem{}
	for len(ids) > 0 {
		batch := ids[:min(len(ids), 100)]
		ids = ids[len(batch):]
		args := []string{"--no-replace-objects", "log", "--no-walk=unsorted", "--no-notes", "--no-show-signature", "--no-patch", "--format=%H%x00%ct%x00%s"}
		args = append(args, batch...)
		data, err := readAIGit(ctx, dir, append(args, "--")...)
		if err != nil {
			return nil, errAIContext
		}
		rows := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		if len(rows) != len(batch) {
			return nil, errAIContext
		}
		for i, row := range rows {
			fields := strings.Split(row, "\x00")
			if len(fields) != 3 || fields[0] != batch[i] {
				return nil, errAIContext
			}
			stamp, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil || stamp < 0 || stamp > 253402300799 {
				return nil, errAIContext
			}
			if !disclosure.CommitSubject(fields[2]) {
				continue
			}
			at := time.Unix(stamp, 0).UTC()
			result[fields[0]] = assistantCommitItem{assistantCommitChoice: assistantCommitChoice{ID: fields[0], At: at}, Title: fields[2]}
		}
	}
	return result, nil
}
