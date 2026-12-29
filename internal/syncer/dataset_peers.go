// 版本化同步通道的设备回执。宿主只传递模块自定义的版本声明，不解释其中的业务对象。
// 回执是当前同步数据集的协议元数据，不能进入用户备份、模块出站或旧客户端读取的前缀。
package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	wb "github.com/tp-life/workbench/syncer"
)

// datasetPeerConsumer 由需要核对设备版本的适配器实现。三个端口均绑定注册时的模块，不能指定其他模块。
type datasetPeerConsumer interface {
	BindDatasetPeersV2(func(context.Context, string, func() ([]byte, error)), func(context.Context) ([][]byte, int, int, error), func(context.Context) bool)
}

// peerReceipt 保存该设备实际导出的协议声明和已读取的其他设备日志位置。没有时间戳，重复同步不产生写入。
type peerReceipt struct {
	Version int              `json:"version"`
	Device  string           `json:"device"`
	Seen    map[string]int64 `json:"seen"`
	Body    json.RawMessage  `json:"body"`
}

// peerChannel 将登记模块固定到当前宿主。每次访问重新获取当前配置和密钥，不能复用已撤权的连接。
type peerChannel struct {
	engine *Engine
	module string
}

const peerRoot = "datasets/peers/v1/"
const maxReceipt = 2 << 20

var errPeerUnavailable = errors.New("当前无法核实同步设备，请检查配置并完成一次同步")

// validPeerID 以 id（设备或模块标识）检查对象键是否为单一路径段，返回布尔值，无错误。
func validPeerID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00") && strings.TrimSpace(id) == id
}

// cursors 根据本机同步账本生成设备到序号的映射，返回映射或读取、格式错误。单次只读，不持锁访问对象存储。
func (ch peerChannel) cursors() (map[string]int64, error) {
	rows, err := ch.engine.st.ListSyncCursors(ch.module)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		if !validPeerID(row.RemoteDeviceID) || row.LastSeq < 0 {
			return nil, errPeerUnavailable
		}
		out[row.RemoteDeviceID] = row.LastSeq
	}
	return out, nil
}

// readPeer 接收 ctx（请求上下文）、be（后端）、secret（当前数据集密钥）、key（完整对象键）和 id（设备标识）。
// 返回校验后的声明或下载、解封及版本错误，缺失须与损坏区分。对象键作为附加认证数据，禁止跨设备套用回执。
func readPeer(ctx context.Context, be wb.Backend, secret []byte, key, id string) (peerReceipt, error) {
	var out peerReceipt
	data, err := be.Get(ctx, key)
	if err != nil {
		return out, err
	}
	if len(data) > maxReceipt {
		return out, errPeerUnavailable
	}
	raw, err := wb.Open(secret, key, data)
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Version != 1 || out.Device != id || out.Seen == nil || len(out.Body) == 0 {
		return peerReceipt{}, errPeerUnavailable
	}
	for sender, seq := range out.Seen {
		if !validPeerID(sender) || sender == id || seq < 0 {
			return peerReceipt{}, errPeerUnavailable
		}
	}
	return out, nil
}

// publish 接收 ctx（同步上下文）、device（导出时的设备标识）、build（无参，返回模块声明或生成错误），无返回值。
// 这份声明仅供清理核对。生成失败尽量撤回旧许可，网络写入失败可能保留旧声明。两种情况都告警，不阻断普通同步。
func (ch peerChannel) publish(ctx context.Context, device string, build func() ([]byte, error)) {
	if ctx.Value(restoreIntent{}) != nil {
		return
	}
	status, err := ch.engine.Status(ctx, false)
	if err != nil || !status.Running || !status.Enabled || status.DeviceID != device {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// 业务正文可能没有变化，但本机账本刚刚无法读取。仅跳过写入会让旧回执继续批准清理。
	// 保留设备和已读游标，将模块声明替换为协议保留的空值。只使用原超时预算，断网不自动重试。
	body, buildErr := build()
	if buildErr != nil || !json.Valid(body) || bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
		body = []byte("null")
		buildErr = errPeerUnavailable
	}
	if err = ch.save(ctx, device, body); err != nil {
		ch.engine.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "warn", Module: ch.module, Summary: "设备版本回执未更新", Detail: "远端可能仍保留旧回执。请先让此设备重新同步，再清理回收站"})
	} else if buildErr != nil {
		ch.engine.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "warn", Module: ch.module, Summary: "设备核对未完成，已撤回清理许可", Detail: "本次仍同步业务数据，请检查本机数据后重新同步"})
	}
}

// save 接收 ctx（超时上下文）、device（设备标识）、body（模块声明），返回访问或写入错误。
// 只在协议内容或其他设备游标变化后写入。本机刚推送的日志不会让下一轮为自身序号再写一份回执。
func (ch peerChannel) save(ctx context.Context, device string, body []byte) error {
	if !validPeerID(device) || !validPeerID(ch.module) || !json.Valid(body) {
		return errPeerUnavailable
	}
	be, secret, err := ch.engine.ModuleBlobChannel(ctx, ch.module)
	if err != nil {
		return err
	}
	if _, ok := be.(*datasetBackend); !ok {
		return errPeerUnavailable
	}
	seen, err := ch.cursors()
	if err != nil {
		return err
	}
	delete(seen, device)
	key := peerRoot + ch.module + "/" + device + ".enc"
	next := peerReceipt{1, device, seen, body}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	prev, err := readPeer(ctx, be, secret, key, device)
	if err == nil {
		old, err := json.Marshal(prev)
		if err != nil {
			return err
		}
		if bytes.Equal(raw, old) {
			return nil
		}
	} else if !errors.Is(err, wb.ErrNotFound) {
		return err
	}
	sealed, err := wb.Seal(secret, key, raw)
	if err != nil {
		return err
	}
	if len(sealed) > maxReceipt {
		return errPeerUnavailable
	}
	return be.Put(ctx, key, sealed, "application/octet-stream")
}

// inspect 用 ctx（预检上下文）汇总已知设备，返回模块回执、缺失数量、进度落后数量及错误。
// 同时核对新旧日志、持久游标和仅拉取过数据的设备。旧端缺声明时绝不按离线天数自动剔除。
func (ch peerChannel) inspect(ctx context.Context) ([][]byte, int, int, error) {
	e := ch.engine
	status, err := e.Status(ctx, false)
	if err != nil || status.Running || !validPeerID(status.DeviceID) || !validPeerID(ch.module) {
		return nil, 0, 0, errPeerUnavailable
	}
	be, secret, err := e.ModuleBlobChannel(ctx, ch.module)
	if err != nil {
		return nil, 0, 0, err
	}
	if _, ok := be.(*datasetBackend); !ok {
		return nil, 0, 0, errPeerUnavailable
	}
	local, err := ch.cursors()
	if err != nil {
		return nil, 0, 0, err
	}
	frontier := map[string]int64{status.DeviceID: 0}
	for id, seq := range local {
		frontier[id] = seq
	}
	logRoot := "sync/" + ch.module + "/logs/"
	logs, err := be.List(ctx, logRoot)
	if err != nil {
		return nil, 0, 0, err
	}
	// 永久清理与同步、恢复必须使用相同的设备及序号解析规则。重复位置或目录错配不能作为已收齐的证明。
	seen := map[logPosition]bool{}
	for _, item := range logs {
		pos, isLog, err := parseLogPosition(item.Key)
		if err != nil || !isLog || pos.module != ch.module || seen[pos] {
			return nil, 0, 0, errPeerUnavailable
		}
		seen[pos] = true
		frontier[pos.device] = max(frontier[pos.device], pos.seq)
	}
	prefix := peerRoot + ch.module + "/"
	list, err := be.List(ctx, prefix)
	if err != nil {
		return nil, 0, 0, err
	}
	peers := map[string]peerReceipt{}
	for _, obj := range list {
		id := strings.TrimSuffix(strings.TrimPrefix(obj.Key, prefix), ".enc")
		if !validPeerID(id) || obj.Key != prefix+id+".enc" || obj.Size > maxReceipt {
			return nil, 0, 0, errPeerUnavailable
		}
		r, err := readPeer(ctx, be, secret, obj.Key, id)
		if err != nil {
			return nil, 0, 0, err
		}
		// 空声明代表已知设备主动撤销了上次确认。继续保留该设备，直到它重新发布有效内容。
		// 读取旧回执的公共函数仍须接受该格式，否则发布端本身也无法覆盖这条记录。
		if bytes.Equal(bytes.TrimSpace(r.Body), []byte("null")) {
			return nil, 0, 0, errPeerUnavailable
		}
		peers[id] = r
		frontier[id] = max(frontier[id], 0)
		// 日志即使已压缩，另一设备记录过的发送方仍属于已知集合。
		for origin, seq := range r.Seen {
			frontier[origin] = max(frontier[origin], seq)
		}
	}
	var missing, behind int
	bodies := make([][]byte, 0, len(peers))
	for id := range frontier {
		r, found := peers[id]
		if !found {
			missing++
			continue
		}
		bodies = append(bodies, r.Body)
		for sender, seq := range frontier {
			if (sender != id && r.Seen[sender] < seq) || (id == status.DeviceID && local[sender] < seq) {
				behind++
				break
			}
		}
	}
	return bodies, missing, behind, nil
}

// idle 接收 ctx（清理提交上下文），返回本机是否空闲且仍启用此模块。读取失败或配置变化时拒绝清理。
// 只读取本机状态，不在业务锁内发起网络请求。新同步开始后，必须先获取同一模块锁才能读取删除基线。
func (ch peerChannel) idle(ctx context.Context) bool {
	status, err := ch.engine.Status(ctx, false)
	if err != nil || status.Running {
		return false
	}
	cfg, err := ch.engine.st.GetSyncSettings()
	return err == nil && cfg.Enabled && cfg.ModuleEnabled(ch.module)
}
