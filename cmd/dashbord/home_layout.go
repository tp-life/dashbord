// 工作台布局兼容处理。可选块由各模块声明，宿主只解释布局协议，不访问组件数据。
package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	wbworkspace "github.com/tp-life/workbench/workspace"
)

// flagshipHome 沿用内核的组件目录、缓存和布局仓储，仅在旧客户端缺少组件标识时补齐其无法编辑的选择。
type flagshipHome struct {
	*wbworkspace.Home
	layouts homeLayoutDefaults
}

// Mount 接收宿主路由 r，注册内核的全部工作台接口，无返回值。重复注册由路由器按原有规则处理。
func (h *flagshipHome) Mount(r chi.Router) {
	h.Home.Mount(homeLayoutRouter{Router: r, layouts: h.layouts})
}

// homeLayoutRouter 只包装内核登记的布局写入接口，避免依赖宿主挂载前缀或影响侧栏导航。
type homeLayoutRouter struct {
	chi.Router
	layouts homeLayoutDefaults
}

// Put 接收相对路径和内核处理器，登记写入路由，无返回值。只对布局请求应用兼容处理，错误通过 HTTP 状态返回。
func (r homeLayoutRouter) Put(pattern string, next http.HandlerFunc) {
	if pattern != "/workspace/layout" || len(r.layouts.optional) == 0 {
		r.Router.Put(pattern, next)
		return
	}
	// 接收响应和请求，按内核相同的大小限制读取一次。补齐失败时不提交缺少选择的布局，避免误展开私人内容。
	r.Router.Put(pattern, func(w http.ResponseWriter, req *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 64<<10))
		var edit wbworkspace.Layout
		if err != nil || json.Unmarshal(raw, &edit) != nil {
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "布局格式不正确"})
			return
		}
		changed, err := r.layouts.completeOptional(&edit)
		if err == nil && changed {
			raw, err = json.Marshal(edit)
		}
		if err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法核对已保存的工作台布局"})
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(raw))
		req.ContentLength = int64(len(raw))
		next(w, req)
	})
}

// completeOptional 接收客户端布局指针 edit，返回是否补齐了字段和读取错误。空布局仍交给内核执行恢复默认。
// 完整编辑包含所有可见及已隐藏的块，只有四个字段均未提及的可选块才可能是旧端不认识的块。
// 兼容读取复用偏好库的单次快照，不加写锁。最终合并、权限过滤、唯一一次保存和同步登记仍由内核完成。
func (s homeLayoutDefaults) completeOptional(edit *wbworkspace.Layout) (bool, error) {
	if len(edit.Order)+len(edit.Hidden)+len(edit.Spans)+len(edit.Side) == 0 {
		return false, nil
	}
	var omitted []string
	for _, id := range s.optional {
		_, sized := edit.Spans[id]
		if !sized && !slices.Contains(edit.Order, id) && !slices.Contains(edit.Hidden, id) && !slices.Contains(edit.Side, id) {
			omitted = append(omitted, id)
		}
	}
	if len(omitted) == 0 {
		return false, nil
	}
	saved, err := s.GetWorkbenchLayout()
	if err != nil {
		return false, err
	}
	// 以客户端认识的组件为排序锚点，用内核的隐藏模块合并规则保留旧位置。不要把未在本次编辑中的动态组件提前插入。
	var anchors []string
	for _, id := range saved.Order {
		if slices.Contains(omitted, id) || slices.Contains(edit.Order, id) {
			anchors = append(anchors, id)
		}
	}
	saved.Order = anchors
	edit.Order = wbworkspace.Merge(saved, *edit, edit.Order, omitted).Order
	for _, id := range omitted {
		// 首次安装时该块还不在已存顺序里，GetWorkbenchLayout 给出的默认隐藏值也必须传入。
		if slices.Contains(saved.Hidden, id) {
			edit.Hidden = append(edit.Hidden, id)
		}
		if slices.Contains(saved.Side, id) {
			edit.Side = append(edit.Side, id)
		}
		if width, ok := saved.Spans[id]; ok {
			if edit.Spans == nil {
				edit.Spans = map[string]int{}
			}
			edit.Spans[id] = width
		}
	}
	return true, nil
}
