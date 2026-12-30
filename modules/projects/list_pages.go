// 项目目录按不可变标识分页。每页带同一目录版本，避免新建、归档、回收或恢复穿插导致前后页不一致。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const listPageSize = 128

var errListChanged = errors.New("项目目录已变化，请重新读取")

// listPage 的 Next 只在仍有下一页时返回。Revision 是本机目录代数，不参与跨端合并或项目写入授权。
type listPage[T any] struct {
	Items    []T    `json:"items"`
	Next     string `json:"next,omitempty"`
	Revision string `json:"revision"`
}

// projectPage 接收 ctx（请求上下文）、after（上一页末键）和 revision（目录代数）。
// 返回兼容旧客户端的完整项目页及读取错误。新目录使用独立列清单，不通过完整配置裁剪摘要。
func (s *Store) projectPage(ctx context.Context, after, revision string) (listPage[Project], error) {
	// 接收 sc（当前行），返回完整项目与下一页可用的标识，解密或读取失败沿用原接口错误。
	scan := func(sc scanner) (Project, string, error) {
		p, err := s.scanProject(sc)
		if err != nil {
			return Project{}, "", err
		}
		return *p, p.ID, nil
	}
	return readProjectPage(ctx, s.db, after, revision, projectCols, scan)
}

// readProjectPage 接收 ctx（请求上下文）、db（项目数据库）、after 和 revision（游标和代数）、
// columns（内部固定列）与 scan（行投影），返回同一代的页面或查询、游标错误。外部参数不能拼入列名。
// 只读事务绑定代数和行集，跨页不持锁。下一行仅用于判断是否有后续页，不解码也不计入已读范围。
func readProjectPage[T any](ctx context.Context, db *sql.DB, after, revision, columns string, scan func(scanner) (T, string, error)) (listPage[T], error) {
	page := listPage[T]{Items: []T{}}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM projects_list_revision WHERE singleton=1").Scan(&page.Revision); err != nil {
		return page, err
	}
	if after != "" && revision != page.Revision {
		return page, errListChanged
	}
	// 额外读取下一行的存在性，不把它作为游标，避免下一页漏掉首项。显示排序在完整目录上统一完成。
	rows, err := tx.QueryContext(ctx, "SELECT "+columns+" FROM projects_live_items WHERE id>? ORDER BY id LIMIT ?", after, listPageSize+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var last string
	for rows.Next() {
		if len(page.Items) == listPageSize {
			page.Next = last
			break
		}
		item, id, err := scan(rows)
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
		last = id
	}
	return page, rows.Err()
}

// summaryPage 接收 ctx（请求上下文）、after、revision（目录游标），返回轻量摘要页及读取或版本错误。
// 与旧入口复用同一事务和分页规则，不允许调用方自行选择列。
func (s *Store) summaryPage(ctx context.Context, after, revision string) (listPage[projectSummary], error) {
	return readProjectPage(ctx, s.db, after, revision, summaryCols, scanSummary)
}

// handleProjectPage 接收 w（HTTP 响应）与 r（带游标的请求），写回项目页或错误，无返回值。
// 首次与续页必须明确区分。响应包含工作区信息，禁止共享缓存和脱离当前权限的重放。
func (m *Module) handleProjectPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	after, rev := q.Get("after"), q.Get("revision")
	if (after == "") != (rev == "") || len(after) > 1024 || len(rev) > 64 {
		writeErr(w, http.StatusBadRequest, errors.New("项目列表游标无效"))
		return
	}
	// 目录页按同一个只读事务取得代数和内容。只向调用者报告服务端读取总耗时，
	// 包括连接等待、扫描和字段解码，不包含响应序列化，也不公开 SQL、项目名、路径或游标。
	started := time.Now()
	var page any
	var err error
	switch q.Get("view") {
	case "summary":
		page, err = m.st.summaryPage(r.Context(), after, rev)
	case "":
		page, err = m.st.projectPage(r.Context(), after, rev)
	default:
		writeErr(w, http.StatusBadRequest, errors.New("不支持的项目目录视图"))
		return
	}
	w.Header().Set("Server-Timing", fmt.Sprintf("project_read;dur=%.3f", float64(time.Since(started))/float64(time.Millisecond)))
	switch {
	case errors.Is(err, errListChanged):
		writeErr(w, http.StatusConflict, errListChanged)
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, errors.New("项目目录读取失败，请重新加载"))
	default:
		writeJSON(w, http.StatusOK, page)
	}
}
