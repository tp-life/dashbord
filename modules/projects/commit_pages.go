// 提交列表按段缓存本机 Git 的有序对象号。缓存不含正文、作者、查询原文或目录，不落库、不进入同步和备份。
package projects

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/modules/projects/domain/repository"
)

const (
	commitPageSize    = 100
	commitSegmentSize = 2000
)

var errCommitPageChanged = errors.New("仓库或筛选结果已变化，请从第一页重新读取")

// commitQuery 仅包含会影响结果顺序和可见集合的条件。翻页位置单独传递，不能由客户端指定任意 Git 参数。
type commitQuery struct {
	All                 bool
	Query, Author, Path string
}

// commitPage 不含提交正文。下一页令牌绑定当前查询、偏移以及多读到的第一个未展示对象。
type commitPage struct {
	Items []Commit `json:"items"`
	Next  string   `json:"next,omitempty"`
}

// commitSegment 存储连续的不可变对象号，末尾允许一个用于判断下一页的额外对象。
type commitSegment struct {
	key   string
	ids   []string
	until time.Time
}

// commitSegments 在模块实例内最多保留八段。锁只保护短时查找和替换，不能让慢 Git 阻塞其他项目。
type commitSegments struct {
	mu      sync.Mutex
	entries [8]commitSegment
	next    int
}

// lookup 接收 key（string，版本和分段起点的摘要），命中返回只读对象号及 true，失效返回未命中，无错误。
func (s *commitSegments) lookup(key string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, item := range s.entries {
		if key == item.key && now.Before(item.until) {
			return item.ids, true
		}
	}
	return nil, false
}

// remember 接收 key（分段摘要）和 ids（只读对象号），无返回值或错误。并发填充同一段时复用已有槽位。
func (s *commitSegments) remember(key string, ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := commitSegment{key: key, ids: ids, until: time.Now().Add(5 * time.Minute)}
	for i := range s.entries {
		if s.entries[i].key == key {
			s.entries[i] = item
			return
		}
	}
	s.entries[s.next] = item
	s.next = (s.next + 1) % len(s.entries)
}

// commitScope 接收 ctx（请求期限）、dir（工作目录）、id（项目标识）及 q（检索条件）。
// 返回范围摘要与当前提交。未产生提交时允许空 HEAD，Git 读取失败或格式异常则停止，不猜测分支。
func commitScope(ctx context.Context, dir, id string, q commitQuery) (string, string, error) {
	raw, err := sourceGit(ctx, dir, "rev-parse", "--revs-only", "HEAD")
	if err != nil {
		return "", "", err
	}
	head := strings.TrimSpace(string(raw))
	if head != "" && !fullCommitID(head) {
		return "", "", errCommitPageChanged
	}
	var refs []byte
	if q.All {
		// 全部分支的顺序也受其他分支、标签和远端引用影响，单独核对 HEAD 无法发现它们的移动。
		refs, err = sourceGit(ctx, dir, "for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)")
		if err != nil {
			return "", "", err
		}
	}
	return timelineHash([]any{"git-log/v1", id, dir, q, head, refs}), head, nil
}

// fullCommitID 接收 id（string），返回是否为 Git 提供的完整对象号，无错误。缩写会随仓库增长产生歧义。
func fullCommitID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && validSHA(id) == nil
}

// commitIDs 接收 ctx、dir（限时本机读取）、head（已核实的引用）、q（过滤条件）、start 和 size（分段起点与容量）。
// 返回按 Git 日期拓扑顺序排列的对象号，最多多探测一条。不能用最后一条的父提交续读，否则合并分支会漏项。
func commitIDs(ctx context.Context, dir, head string, q commitQuery, start, size int) ([]string, error) {
	args := []string{"rev-list", "--date-order", "--max-count=" + strconv.Itoa(size+1), "--skip=" + strconv.Itoa(start)}
	if q.Query != "" {
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep="+q.Query)
	}
	if q.Author != "" {
		args = append(args, "--regexp-ignore-case", "--author="+q.Author)
	}
	if q.All {
		args = append(args, "--all")
	} else if head != "" {
		args = append(args, head)
	} else {
		return nil, nil
	}
	args = append(args, "--")
	if q.Path != "" {
		args = append(args, q.Path)
	}
	raw, err := sourceGit(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(raw))
	if len(ids) > size+1 {
		return nil, errCommitPageChanged
	}
	for _, id := range ids {
		if !fullCommitID(id) {
			return nil, errCommitPageChanged
		}
	}
	return ids, nil
}

// commitSummaries 接收 ctx、dir 和已核实的 ids（本页完整对象号），返回同序摘要或读取错误。
// 分支装饰、作者和标题只为可见页展开。零字节分隔避免标题中的换行、制表符或记录分隔符破坏页边界。
func commitSummaries(ctx context.Context, dir string, ids []string) ([]Commit, error) {
	rows := make([]Commit, 0, len(ids))
	if len(ids) == 0 {
		return rows, nil
	}
	args := []string{"log", "--no-walk=unsorted", "--no-notes", "--no-show-signature", "--no-patch", "-z", "--decorate=short", "--format=tformat:%H%x00%P%x00%an%x00%ae%x00%at%x00%D%x00%s"}
	args = append(args, ids...)
	raw, err := sourceGit(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		var fields [7]string
		for j := range fields {
			part, rest, ok := bytes.Cut(raw, []byte{0})
			if !ok {
				return nil, errCommitPageChanged
			}
			fields[j], raw = string(part), rest
		}
		ts, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil || fields[0] != id {
			return nil, errCommitPageChanged
		}
		row := Commit{SHA: id, Parents: strings.Fields(fields[1]), Author: fields[2], AuthorEmail: fields[3], At: time.Unix(ts, 0).UTC(), Subject: fields[6]}
		if fields[5] != "" {
			row.Refs = strings.Split(fields[5], ", ")
		}
		rows = append(rows, row)
	}
	if len(raw) != 0 {
		return nil, errCommitPageChanged
	}
	return rows, nil
}

// readCommitPage 接收 ctx（单次请求期限）、id、dir（已绑定项目与路径）、q（检索条件）、skip（行偏移）和 cursor（边界回执）。
// 返回最多一百条摘要。提交集合变化时拒绝拼接，取消或失败的分段不写缓存。每次命中仍核对当前引用。
func (m *Module) readCommitPage(ctx context.Context, id, dir string, q commitQuery, skip int, cursor string) (commitPage, error) {
	var page commitPage
	if skip < 0 || skip%commitPageSize != 0 || (skip == 0) != (cursor == "") {
		return page, errCommitPageChanged
	}
	scope, head, err := commitScope(ctx, dir, id, q)
	if err != nil {
		return page, err
	}
	// 首屏仅遍历一页。用户选择继续时再读取一段，后续多页不再反复从仓库起点跳过相同的提交。
	start, size := 0, commitPageSize
	if skip > 0 {
		size = commitSegmentSize
		start = commitPageSize + (skip-commitPageSize)/size*size
	}
	key := timelineHash([]any{scope, start})
	ids, hit := m.commitPages.lookup(key)
	if !hit {
		ids, err = commitIDs(ctx, dir, head, q, start, size)
		if err != nil {
			return page, err
		}
	}
	offset := skip - start
	if skip > 0 && (offset < 0 || offset >= len(ids) || cursor != timelineHash([]any{scope, skip, ids[offset]})) {
		return page, errCommitPageChanged
	}
	end := min(len(ids), offset+commitPageSize)
	page.Items, err = commitSummaries(ctx, dir, ids[offset:end])
	if err != nil {
		return page, err
	}
	if end < len(ids) {
		page.Next = timelineHash([]any{scope, start + end, ids[end]})
	}
	after, _, err := commitScope(ctx, dir, id, q)
	if err != nil {
		return commitPage{}, err
	}
	if scope != after {
		return commitPage{}, errCommitPageChanged
	}
	if err := ctx.Err(); err != nil {
		return commitPage{}, err
	}
	if !hit {
		m.commitPages.remember(key, ids)
	}
	return page, nil
}

// handleCommitPage 接收 w（响应）、r（分页请求）、p（授权项目快照）和 dir（本机路径），无返回值。
// 先校验输入再启动 Git。完成后只读核对项目绑定，单行查询不持事务或写锁跨越外部命令。
func (m *Module) handleCommitPage(w http.ResponseWriter, r *http.Request, p *Project, dir string) {
	w.Header().Set("Cache-Control", "private, no-store")
	values := r.URL.Query()
	q := commitQuery{All: values.Get("all") == "1", Query: strings.TrimSpace(values.Get("q")), Author: strings.TrimSpace(values.Get("author")), Path: strings.TrimSpace(values.Get("path"))}
	cursor := values.Get("cursor")
	skip, err := strconv.Atoi(values.Get("skip"))
	if values.Get("skip") == "" {
		skip, err = 0, nil
	}
	if err != nil || skip < 0 || skip > 100000000 || skip%commitPageSize != 0 || (skip == 0) != (cursor == "") ||
		(skip > 0 && len(cursor) != 64) || len(q.Query) > 2048 || len(q.Author) > 512 || strings.ContainsRune(q.Query+q.Author, 0) ||
		repository.CheckSourcePath(q.Path) != nil || values.Get("ref") != "" {
		writeErr(w, 400, errors.New("请核对历史筛选条件并从第一页重新读取"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	page, err := m.readCommitPage(ctx, p.ID, dir, q, skip, cursor)
	if r.Context().Err() != nil {
		return
	}
	if errors.Is(err, errCommitPageChanged) {
		writeErr(w, 409, err)
		return
	}
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	var current string
	if err := m.st.db.QueryRowContext(ctx, "SELECT local_dir FROM projects_live_items WHERE id=?", p.ID).Scan(&current); err != nil || current != p.LocalDir {
		writeErr(w, 409, errCommitPageChanged)
		return
	}
	writeJSON(w, 200, page)
}
