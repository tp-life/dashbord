// 书架独占原件和定位符。查询结果只用于当前选择，既不发放持久授权，也不触发云端下载。
package books

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// bookMarkRequest 区分标题查询与单条核对，避免通过列表一次读取整本书的摘录。
type bookMarkRequest struct {
	Action  string `json:"action"`
	Query   string `json:"query"`
	Mark    string `json:"mark"`
	Excerpt bool   `json:"excerpt"`
}

// bookMarkOption 的定位目标只用于一次导航。精确位置留给阅读器在书内查找。
type bookMarkOption struct {
	Mark    string `json:"mark"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Target  string `json:"target,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// bookMarkResult 的空列表同时表示标记失效、文件缺失或无结果。
type bookMarkResult struct {
	Items []bookMarkOption `json:"items"`
}

var readingMark = broker.Cap[bookMarkRequest, bookMarkResult]("books.reading_mark.v1")

// readingMarks 接收请求上下文、总线确认的调用者和查询，返回候选或一条已核对的书签或划线。
// 拒绝外部调用和混合查询，数据库及取消错误向上传递。单条只读查询获得一致视图，无需写锁或事务。
func (m *Module) readingMarks(ctx context.Context, caller broker.Caller, q bookMarkRequest) (bookMarkResult, error) {
	out := bookMarkResult{Items: []bookMarkOption{}}
	if !caller.Internal || caller.Kind != "builtin" || caller.ID != "practice" {
		return out, broker.ErrCapabilityDenied
	}
	const base = ` FROM book_annotations a JOIN books b ON a.book_id=b.id WHERE a.locator<>'' AND a.kind IN ('bookmark','highlight') `
	switch {
	case q.Action == "find" && q.Mark == "" && !q.Excerpt && len(q.Query) <= 400:
		// 仅匹配标题。绑定参数和 instr 令百分号等输入保持字面含义，搜索不扫描批注或划线内容。
		rows, err := m.st.db().QueryContext(ctx, `SELECT a.id,substr(b.title,1,180),substr(trim(a.chapter || ' ' || a.page_label),1,120),a.kind`+base+` AND instr(lower(b.title),lower(?))>0 ORDER BY a.created_at DESC,a.id LIMIT 20`, strings.TrimSpace(q.Query))
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			var o bookMarkOption
			if err := rows.Scan(&o.Mark, &o.Title, &o.Label, &o.Kind); err != nil {
				return bookMarkResult{}, err
			}
			out.Items = append(out.Items, o)
		}
		return out, rows.Err()
	case q.Action == "inspect" && len(q.Mark) == 36 && q.Query == "":
		var o bookMarkOption
		var sha, locator, exact string
		err := m.st.db().QueryRowContext(ctx, `SELECT a.id,substr(b.title,1,180),substr(trim(a.chapter || ' ' || a.page_label),1,120),a.kind,b.id,b.file_sha256,a.locator,a.exact`+base+` AND a.id=?`, q.Mark).Scan(&o.Mark, &o.Title, &o.Label, &o.Kind, &o.Target, &sha, &locator, &exact)
		if err == sql.ErrNoRows {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		// 不接受来自未授权目录的文件。先结束查询再检查文件表，单连接宿主也不会在嵌套读取时等待自己。
		if !validSHA(sha) || o.Target != BookIDForSHA(sha) {
			return out, nil
		}
		if !isRegular(m.storedPath(sha)) && !m.currentWatchBook(ctx, sha) {
			return out, nil
		}
		// 只对书的内容地址和定位事实做摘要。调整颜色、标题或个人批注不改变原件位置。
		raw, _ := json.Marshal([]string{sha, o.Kind, o.Mark, locator, exact})
		o.Stamp = fmt.Sprintf("%x", sha256.Sum256(raw))
		if q.Excerpt && o.Kind == "highlight" {
			r := []rune(exact)
			o.Excerpt = string(r[:min(500, len(r))])
		}
		out.Items = append(out.Items, o)
		return out, ctx.Err()
	default:
		return out, broker.ErrCapabilityDenied
	}
}

// currentWatchBook 接收请求上下文和书架登记的内容摘要，返回监视目录下的原件是否仍匹配。
// 读取本机配置与索引均为单条查询，不持事务等待磁盘。关闭监视、撤权、原地替换、超时或读取异常时一律视作不可用。
func (m *Module) currentWatchBook(ctx context.Context, sha string) bool {
	if !m.localFSAllowed() {
		return false
	}
	root := m.st.GetBooksLocalSettings().WatchDir
	if root == "" {
		return false
	}
	if strings.HasPrefix(root, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		root = filepath.Join(home, root[2:])
	}
	entry, err := m.st.GetBookFile(sha)
	if err != nil || !isBookName(entry.LocalPath) {
		return false
	}
	rel, err := filepath.Rel(root, entry.LocalPath)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	// 目录内替换的同名文件不能复用旧标记。限制目录边界、文件类型与总量，按块核验以便在读取大书时及时响应取消。
	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBookBytes {
		return false
	}
	sum := sha256.New()
	buf := make([]byte, 128<<10)
	reader := io.LimitReader(f, maxBookBytes+1)
	var total int64
	for ctx.Err() == nil {
		n, err := reader.Read(buf)
		total += int64(n)
		if total > maxBookBytes {
			return false
		}
		sum.Write(buf[:n])
		if err == io.EOF {
			return total == info.Size() && fmt.Sprintf("%x", sum.Sum(nil)) == sha
		}
		if err != nil {
			return false
		}
	}
	return false
}

// tutorPassageRequest 仅接受本轮讲解或出题授权的标记与已见指纹。定位预览、普通检索及旧版自测请求均不能用于此能力。
type tutorPassageRequest struct {
	Mark    string `json:"mark"`
	Stamp   string `json:"stamp"`
	Purpose string `json:"purpose"`
}

// tutorPassageText 只返回已核对的划线，最多五百字，不向学习模块附加标题、上下文、路径或批注。
type tutorPassageText struct {
	Text string `json:"text"`
}

var tutorPassage = broker.Cap[tutorPassageRequest, tutorPassageText]("books.tutor_passage.v1")

// readTutorPassage 接收请求上下文、总线认证身份和单条划线授权，返回当前可用文字或拒绝、读取错误。
// 复用本模块定位器的只读查询和来源权限检查，不持有跨请求锁。每次重新验证原件，版本不符时不得返回新版文字。
func (m *Module) readTutorPassage(ctx context.Context, caller broker.Caller, q tutorPassageRequest) (tutorPassageText, error) {
	var empty tutorPassageText
	// 选段只开放单次讲解和独立出题。两种用途均须经原有调用身份、内容权限和版本校验，不允许整库提取或持久授权。
	if (q.Purpose != "coach" && q.Purpose != "variation") || len(q.Stamp) != 64 || len(q.Mark) != 36 {
		return empty, broker.ErrCapabilityDenied
	}
	result, err := m.readingMarks(ctx, caller, bookMarkRequest{Action: "inspect", Mark: q.Mark, Excerpt: true})
	if err != nil {
		return empty, err
	}
	if len(result.Items) != 1 {
		return empty, broker.ErrCapabilityDenied
	}
	entry := result.Items[0]
	if entry.Kind != "highlight" || entry.Mark != q.Mark || entry.Stamp != q.Stamp || strings.TrimSpace(entry.Excerpt) == "" {
		return empty, broker.ErrCapabilityDenied
	}
	return tutorPassageText{Text: entry.Excerpt}, ctx.Err()
}
