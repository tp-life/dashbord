// 配置历史只读取本次执行设备的加密回执。草稿仍为现有部署实例配置，读取、对照和复制均不触发构建或激活。
package deploy

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/records"
)

// configurationView 只包含历史索引、版本和脱敏差异，不能将保存原值的内部快照嵌入此结构。
type configurationView struct {
	Draft     time.Time                      `json:"draft"`
	Latest    *records.ConfigurationVersion  `json:"latest,omitempty"`
	Versions  []records.ConfigurationVersion `json:"versions"`
	More      bool                           `json:"more"`
	Selected  string                         `json:"selected,omitempty"`
	Note      string                         `json:"note,omitempty"`
	Changes   []delivery.Change              `json:"changes"`
	Overrides []delivery.Change              `json:"overrides"`
	Copyable  bool                           `json:"copyable"`
}

// handleConfigurationHistory 接收 w（响应）与 r（实例、可选回执和偏移），无返回值。无本机历史时也能检查默认值与实例覆盖。
// 查询不连接目标。多个查询间可能发生新的交付，因此用首项身份、实例版本和最后部署时间标明证据范围。
func (s *Server) handleConfigurationHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	d, err := s.Store.GetDeployment(chi.URLParam(r, "id"))
	if err != nil || d == nil || d.ID != chi.URLParam(r, "id") {
		writeErr(w, 404, errors.New("实例不可用"))
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	p, err := s.Store.GetProject(d.ProjectID)
	if err != nil || p == nil || p.ID != d.ProjectID {
		writeErr(w, 409, errors.New("项目配置不可用"))
		return
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			writeErr(w, 400, errors.New("无效的历史页码"))
			return
		}
	}
	const pageSize = 20
	versions, err := s.Store.ConfigurationVersions(d.ID, offset, pageSize+1)
	if err != nil {
		writeErr(w, 500, errors.New("读取本机发布历史失败"))
		return
	}
	latest := versions
	if offset > 0 {
		latest, err = s.Store.ConfigurationVersions(d.ID, 0, 1)
		if err != nil {
			writeErr(w, 500, errors.New("无法核对最近成功版本"))
			return
		}
	}
	draft := records.CaptureConfiguration("", d, p)
	view := configurationView{Draft: d.UpdatedAt, Versions: versions, More: len(versions) > pageSize, Overrides: draft.OverrideChanges()}
	if view.More {
		view.Versions = versions[:pageSize]
	}
	if len(latest) > 0 {
		view.Latest = &latest[0]
		if d.RuntimeStatus == "unknown" || d.LastDeployedAt == nil || !d.LastDeployedAt.Equal(view.Latest.AppliedAt) || d.CurrentRelease != view.Latest.Version {
			view.Note = "实例部署记录已变化，最近本机成功版本仅供参考"
		}
	}
	revision := r.URL.Query().Get("revision")
	if revision == "" && len(view.Versions) > 0 {
		revision = view.Versions[0].ID
	}
	for _, item := range view.Versions {
		if item.ID != revision {
			continue
		}
		view.Selected = item.ID
		if !item.Available {
			view.Note = "此回执没有配置快照，无法推断当时内容"
			break
		}
		prior, readErr := s.Store.ReadConfiguration(d.ID, item.ID)
		if readErr != nil || prior.ReleaseID != item.ID || !prior.Matches(d) {
			view.Note = "配置无法解密或目标范围已变化，已停用对照和复制"
			break
		}
		view.Changes = records.ConfigurationChanges(prior, draft)
		view.Copyable = !p.Recycled && !d.HostMissing && prior.HasDraftChanges(draft)
		break
	}
	if revision != "" && view.Selected == "" {
		writeErr(w, 409, errors.New("历史列表已变化，请刷新后重新选择"))
		return
	}
	// 历史分页和解密不跨查询持锁。读取期间若切换了草稿或目标，不能把旧变量名与新的生效版本拼成一份对照。
	current, err := s.Store.GetDeployment(d.ID)
	if err != nil || current == nil || !current.UpdatedAt.Equal(d.UpdatedAt) || !draft.Matches(current) || current.CurrentRelease != d.CurrentRelease {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	writeJSON(w, 200, view)
}

// handleCopyConfiguration 接收 w（响应）和 r（版本号、草稿时间与确认），无返回值。只恢复实例覆盖变量和内联文件。
// 范围核对和写入共用恢复窗口。保留当前项目默认值、环境、主机、代理和进程设置，另行确认交付后才影响目标。
func (s *Server) handleCopyConfiguration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in struct {
		Revision string    `json:"revision"`
		Draft    time.Time `json:"draft"`
		Confirm  bool      `json:"confirm"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Revision == "" || in.Draft.IsZero() || !in.Confirm {
		writeErr(w, 400, errors.New("请明确确认要复制的版本和当前草稿"))
		return
	}
	done := s.beginInstanceChange(w)
	if done == nil {
		return
	}
	defer done()
	d, err := s.Store.GetDeployment(chi.URLParam(r, "id"))
	if err != nil || d == nil || d.ID != chi.URLParam(r, "id") || !d.UpdatedAt.Equal(in.Draft) || d.HostMissing {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	p, err := s.Store.GetProject(d.ProjectID)
	if err != nil || p == nil || p.ID != d.ProjectID || p.Recycled {
		writeErr(w, 409, errors.New("当前项目不允许修改草稿"))
		return
	}
	if host, err := s.Store.GetHost(d.HostID); err != nil || host == nil || host.ID != d.HostID {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	previous, err := s.Store.ReadConfiguration(d.ID, in.Revision)
	if err != nil || previous.ReleaseID != in.Revision || !previous.Matches(d) {
		writeErr(w, 409, errors.New("本机版本不可用或部署目标已变化"))
		return
	}
	if !previous.HasDraftChanges(records.CaptureConfiguration("", d, p)) {
		writeErr(w, 409, errors.New("草稿中的变量与文件已经相同"))
		return
	}
	saved, err := s.Store.CopyConfigurationDraft(*d, previous)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if s.Events != nil {
		s.Events.Publish(events.Event{Type: "deploy.configuration.changed", Source: "deploy", Summary: "部署配置草稿已更新"})
	}
	// 客户端只需要新的配置版本与同步登记状态，不能把含密钥的完整实例对象带回历史面板。
	writeJSON(w, 200, struct {
		Updated time.Time `json:"updated_at"`
		Pending bool      `json:"sync_pending"`
	}{saved.UpdatedAt, saved.SyncPending})
}
