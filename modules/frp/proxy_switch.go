// 隧道启停是本机客户端操作。客户端、隧道和本次版本标识均不进入 FRP 服务端配置的同步、快照或按模块备份。
package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"

	frpkit "dashbord/modules/frp/kit"
)

// handleSwitchProxy 接收 w（http.ResponseWriter）与 r（*http.Request），写入启停结果，无返回值。
// 参数错误、配置冲突和运行端未确认分别返回 400、409 和 502。校验、写入和运行端应用串行使用同一客户端锁。
func (m *Module) handleSwitchProxy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled  *bool  `json:"enabled"`
		Revision string `json:"revision"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || req.Enabled == nil || len(req.Revision) != 64 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定启停状态及原隧道版本"))
		return
	}
	id := chi.URLParam(r, "id")
	initial, err := m.st.GetFrpProxy(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errProxyChanged)
		} else {
			httpx.WriteErr(w, http.StatusInternalServerError, errors.New("无法读取隧道"))
		}
		return
	}
	unlock := m.lockKey("client:" + initial.ClientID)
	defer unlock()
	old, err := m.st.GetFrpProxy(id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusInternalServerError, errors.New("无法复核隧道配置"))
		return
	}
	if err != nil || old.ClientID != initial.ClientID || old.Revision != req.Revision || old.Enabled == *req.Enabled {
		httpx.WriteErr(w, http.StatusConflict, errProxyChanged)
		return
	}
	client, server, err := m.loadClientServer(old.ClientID)
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, err)
		return
	}
	// 停用必须允许撤下过时配置。启用前校验端口、访问端和本机目录，不能在开关操作中重新生成丢失的密钥。
	if *req.Enabled {
		if old.SecretUnreadable || isP2P(old.Type) && old.SecretKey == "" {
			httpx.WriteErr(w, http.StatusConflict, errors.New("隧道凭据不可用，请在编辑页重新配置"))
			return
		}
		candidate := *old
		candidate.Enabled = true
		if err := m.validateProxy(&candidate, server); err != nil {
			writeProxyErr(w, err)
			return
		}
	}
	saved, err := m.st.switchProxy(r.Context(), old, *req.Enabled)
	if err != nil {
		if errors.Is(err, errProxyChanged) {
			httpx.WriteErr(w, http.StatusConflict, err)
		} else {
			httpx.WriteErr(w, http.StatusInternalServerError, errors.New("无法保存隧道开关，请刷新后核对"))
		}
		return
	}
	// 沿用现有的 90 秒应用预算。客户端未确认时仅尝试一次有版本条件的本机补偿，不能根据超时断言运行端已还原。
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	var rollbackErr error
	// 无参数，返回值通过 rollbackErr 传回。请求取消后仍给予本机数据库最多三秒完成条件补偿。
	res, err := m.commit(ctx, client, server, saved.Type == frpkit.TypeHTTP, func() {
		rollbackCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer stop()
		_, rollbackErr = m.st.switchProxy(rollbackCtx, saved, old.Enabled)
	})
	if err != nil {
		m.emitChanged("FRP 隧道状态待核对")
		if rollbackErr != nil {
			httpx.WriteErr(w, http.StatusBadGateway, errors.New("开关应用和本机还原均未确认，请核对配置及运行状态"))
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, errors.New("本机开关已还原，请核对客户端运行状态"))
		return
	}
	if isP2P(saved.Type) {
		res.Warning = joinWarn(res.Warning, m.refreshVisitors(ctx, saved.ID, false))
	}
	if saved.Enabled {
		res.Warning = joinWarn(res.Warning, m.probeWarning(ctx, client, saved))
	}
	m.emitChanged("更新 FRP 隧道开关")
	httpx.WriteJSON(w, http.StatusOK, res)
}
