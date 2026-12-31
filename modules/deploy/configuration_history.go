// 配置历史只读取本次执行设备的加密回执。草稿仍为现有部署实例配置，读取、对照和复制均不触发构建或激活。
package deploy

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// configurationView 只包含历史索引、版本和脱敏差异，不能将保存原值的内部快照嵌入此结构。
type configurationView struct {
	Deployment   string                         `json:"deployment_id"`
	SampledAt    time.Time                      `json:"sampled_at"`
	Draft        time.Time                      `json:"draft"`
	Latest       *records.ConfigurationVersion  `json:"latest,omitempty"`
	Versions     []records.ConfigurationVersion `json:"versions"`
	More         bool                           `json:"more"`
	Selected     string                         `json:"selected,omitempty"`
	Note         string                         `json:"note,omitempty"`
	Changes      []delivery.Change              `json:"changes"`
	Overrides    []delivery.Change              `json:"overrides"`
	Copyable     bool                           `json:"copyable"`
	Confirmation string                         `json:"confirmation,omitempty"`
	ExpiresAt    *time.Time                     `json:"expires_at,omitempty"`
}

// copyBinding 接收 d（*deploymodel.Deployment，当前草稿）、p（*records.Project，项目投影）与 prior（records.ReleaseConfiguration，所选历史）。
// 返回仅驻留进程内的对照范围或关联错误。主机和项目均通过只读端口解析，不跨能力调用持有数据库事务。
// 同号历史被重新导入或相同时间戳下变量改变时，脱敏后的变更条数可能完全相同，因此必须绑定原始内容。
func (s *Server) copyBinding(d *deploymodel.Deployment, p *records.Project, prior records.ReleaseConfiguration) (deployer.TargetBinding, error) {
	h, err := s.Store.GetHost(d.HostID)
	if err != nil {
		return deployer.TargetBinding{}, delivery.ErrTargetChanged
	}
	target, err := deployer.BindTarget(d, p, h)
	if err != nil {
		return deployer.TargetBinding{}, delivery.ErrTargetChanged
	}
	raw, err := json.Marshal(struct {
		Target  deployer.TargetBinding
		History records.ReleaseConfiguration
	}{target, prior})
	if err != nil {
		return deployer.TargetBinding{}, delivery.ErrTargetChanged
	}
	return sha256.Sum256(raw), nil
}

// handleConfigurationHistory 接收 w（响应）与 r（实例、可选回执和偏移），无返回值。无本机历史时也能检查默认值与实例覆盖。
// 查询不连接目标。多个查询间可能发生新的交付，因此用首项身份、实例版本和最后部署时间标明证据范围。
func (s *Server) handleConfigurationHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	epoch := s.copies.generation()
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
	view := configurationView{Deployment: d.ID, Draft: d.UpdatedAt, Versions: versions, More: len(versions) > pageSize, Overrides: draft.OverrideChanges()}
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
	var selection records.ReleaseConfiguration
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
		if !p.Recycled && !d.HostMissing && prior.HasDraftChanges(draft) {
			selection = prior
		}
		break
	}
	if revision != "" && view.Selected == "" {
		writeErr(w, 409, errors.New("历史列表已变化，请刷新后重新选择"))
		return
	}
	// 历史分页和解密不跨查询持锁。读取期间若切换了草稿或目标，不能把旧变量名与新的生效版本拼成一份对照。
	current, err := s.Store.GetDeployment(d.ID)
	if err != nil || current == nil || !current.UpdatedAt.Equal(d.UpdatedAt) || !draft.Matches(current) ||
		current.CurrentRelease != d.CurrentRelease || !reflect.DeepEqual(current.LastDeployedAt, d.LastDeployedAt) {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	// 项目默认值变化不会推进实例时间戳。读完历史后再次核对同一组输入，禁止将旧差异签给新草稿。
	project, err := s.Store.GetProject(current.ProjectID)
	if err != nil || project == nil || project.ID != p.ID || project.Recycled != p.Recycled ||
		!reflect.DeepEqual(draft, records.CaptureConfiguration("", current, project)) {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	if selection.ReleaseID != "" {
		binding, bindErr := s.copyBinding(current, project, selection)
		if bindErr == nil && r.Context().Err() == nil {
			now := time.Now()
			permit := controlPermit{id: current.ID, action: selection.ReleaseID, binding: binding, expires: now.Add(2 * time.Minute)}
			view.Confirmation = s.copies.issue(permit, epoch, now)
			if view.Confirmation != "" {
				view.Copyable = true
				view.ExpiresAt = &permit.expires
			}
		}
		// 目标不可用或正在复制时仍允许只读查看历史，不返回可用于覆盖草稿的标识。
		if !view.Copyable {
			view.Note = "暂时无法确认复制范围，请核对目标并刷新历史"
		}
	}
	// 返回出具对照时的设备时钟，浏览器只按剩余时长计时，避免两端时钟不一致让旧确认继续可点。
	view.SampledAt = time.Now()
	writeJSON(w, 200, view)
}

// handleCopyConfiguration 接收 w（响应）和 r（版本号、草稿时间与确认），无返回值。只恢复实例覆盖变量和内联文件。
// 范围核对和写入共用恢复窗口。保留当前项目默认值、环境、主机、代理和进程设置，另行确认交付后才影响目标。
func (s *Server) handleCopyConfiguration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in struct {
		Revision     string    `json:"revision"`
		Draft        time.Time `json:"draft"`
		Confirm      bool      `json:"confirm"`
		Confirmation string    `json:"confirmation"`
	}
	if !decodeDeliveryInput(http.MaxBytesReader(w, r.Body, 4096), &in, false) || in.Revision == "" || in.Draft.IsZero() || !in.Confirm {
		s.copies.discard(in.Confirmation)
		writeErr(w, 400, errors.New("请明确确认要复制的版本和当前草稿"))
		return
	}
	// 在读取待写入的密钥前一次性领取。目标不符、读取失败或后续写入冲突均要求重新查看差异。
	permit, release := s.copies.take(in.Confirmation, chi.URLParam(r, "id"), in.Revision, time.Now())
	if release == nil {
		writeErr(w, 409, errors.New("复制确认缺失、已使用或已过期，请刷新历史"))
		return
	}
	defer release()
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
	previous, err := s.Store.ReadConfiguration(d.ID, in.Revision)
	if err != nil || previous.ReleaseID != in.Revision || !previous.Matches(d) {
		writeErr(w, 409, errors.New("本机版本不可用或部署目标已变化"))
		return
	}
	binding, err := s.copyBinding(d, p, previous)
	if err != nil || binding != permit.binding || !time.Now().Before(permit.expires) || r.Context().Err() != nil {
		writeErr(w, 409, errors.New("历史内容、项目配置或目标已变化，请重新核对差异"))
		return
	}
	if !previous.HasDraftChanges(records.CaptureConfiguration("", d, p)) {
		writeErr(w, 409, errors.New("草稿中的变量与文件已经相同"))
		return
	}
	// 读取历史、连接投影和差异期间可能发生停用。原确认已领取，不能仅依赖清空待用名册。
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	if r.Context().Err() != nil || !s.copies.current(d.ID, in.Confirmation, permit.expires) {
		writeErr(w, 409, delivery.ErrTargetChanged)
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
		Deployment string    `json:"deployment_id"`
		Revision   string    `json:"revision"`
		Draft      time.Time `json:"draft"`
		Updated    time.Time `json:"updated_at"`
		Pending    bool      `json:"sync_pending"`
	}{d.ID, in.Revision, d.UpdatedAt, saved.UpdatedAt, saved.SyncPending})
}
