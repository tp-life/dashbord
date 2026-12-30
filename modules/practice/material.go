// 学习资料的 HTTP、SQLite 与同步适配器。用户录入的引用随学习模块同步，原件、授权和任何本机副本均不在此表中保存。
package practice

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// materialRows 接收内部查询条件和绑定参数，返回资料修订或读取错误。使用调用方事务快照，单条只读查询无需额外锁。
func (s *Store) materialRows(where string, args ...any) ([]domain.MaterialRevision, error) {
	rows, err := s.db().Query("SELECT body FROM practice_materials "+where+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MaterialRevision
	for rows.Next() {
		var body []byte
		var r domain.MaterialRevision
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MaterialRevisions 接收资料号或空串，返回该资料或全量历史及存储错误。复用当前读写事务，允许父版本乱序到达。
func (s *Store) MaterialRevisions(id string) ([]domain.MaterialRevision, error) {
	if id == "" {
		return s.materialRows("")
	}
	return s.materialRows("WHERE material=?", id)
}

// CitationCardAvailable 接收卡片编号，返回普通卡的可引用性及数据库错误。与资料写入共用同一事务，只读标识与来源类别，
// 不读取卡面或面试记录。无卡返回不可用，其他数据库错误必须让调用者回滚。
func (s *Store) CitationCardAvailable(id string) (bool, error) {
	var ok bool
	err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_cards WHERE id=? AND source_kind<>'interview' AND status!='withdrawn')", id).Scan(&ok)
	return ok, err
}

// 限定常用公开定位片段，避免把单点登录返回的令牌参数或授权串作为资料定位保存。
var materialPosition = regexp.MustCompile(`^(page=[1-9][0-9]{0,7}|t=[0-9]+(\.[0-9]+)?(,[0-9]+(\.[0-9]+)?)?)$`)

// validateMaterialURL 接收用户提供的外链，返回不适合携带的地址错误。只允许可手工打开的公开网页，不发起网络请求。
// 带账号、签名、查询凭据或本机路径的地址不进入同步。常用视频编号等公开参数仅允许有限字符，其他定位可单独填写。
func validateMaterialURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.ContainsAny(raw, "\\ \t\r\n") || (strings.ContainsAny(u.Fragment, "?=&") && !materialPosition.MatchString(u.Fragment)) {
		return errors.New("请使用不含账号、密钥和本机路径的公开 HTTP 或 HTTPS 链接")
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return errors.New("资料链接的查询参数无效")
	}
	for k, vs := range values {
		if !(k == "v" || k == "id" || k == "page" || k == "t" || k == "p") || len(vs) != 1 || len(vs[0]) > 128 || strings.ContainsAny(vs[0], "&=/?#@:\\") {
			return errors.New("请去掉签名或额外查询参数，只保留公开链接，章节与时间可另填")
		}
	}
	return nil
}

// decodeMaterial 接收同步记录，返回经实体键、摘要、标识和领域规则核对的修订或错误。禁止物理删除及夹带未知字段。
func decodeMaterial(rec syncer.ChangeRecord) (domain.MaterialRevision, error) {
	var r domain.MaterialRevision
	dec := json.NewDecoder(bytes.NewReader(rec.Payload))
	dec.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > 512<<10 || dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF || r.ID != rec.EntityID || r.Parents == nil || r.Value.Links == nil || r.Value.Tags == nil || makeRec("material", r.ID, r).Hash != rec.Hash {
		return r, errors.New("资料修订标识、格式或摘要错误")
	}
	for _, id := range append([]string{r.ID, r.Material}, r.Parents...) {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return r, errors.New("资料操作号无效")
		}
	}
	if err := validateMaterialURL(r.Value.Source.URL); err != nil {
		return r, err
	}
	return r, r.Validate()
}

// applyMaterial 接收本地或远端修订，返回合入结果或错误。事务内核对同号重放和因果链，缺失关联可稍后补齐，不产生反向同步。
func (s *Store) applyMaterial(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	r, err := decodeMaterial(rec)
	if err != nil {
		return zero, err
	}
	result := syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}
	rows, err := s.materialRows("WHERE material=? OR id=?", r.Material, r.ID)
	if err != nil {
		return zero, err
	}
	for _, old := range rows {
		if old.ID != r.ID {
			continue
		}
		if makeRec("material", old.ID, old).Hash != rec.Hash {
			return zero, errors.New("同一资料操作已有不同内容")
		}
		return result, nil
	}
	if _, err = domain.MaterialHistory(append(rows, r)); err != nil {
		return zero, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return zero, err
	}
	if _, err = s.db().Exec("INSERT INTO practice_materials(id,material,body) VALUES(?,?,?)", r.ID, r.Material, string(raw)); err != nil {
		return zero, err
	}
	result.NotifyChange = true
	return result, nil
}

// AppendMaterial 接收本地确认的修订，返回写入或登记错误。内容与出站意图在同一事务中提交，移除也以修订而非墓碑表示。
func (s *Store) AppendMaterial(r domain.MaterialRevision) error {
	if s.tx == nil {
		return errors.New("资料修改缺少事务")
	}
	result, err := s.applyMaterial(makeRec("material", r.ID, r))
	if err != nil {
		return err
	}
	if result.NotifyChange {
		s.recordSyncChange("material", r.ID, false)
	}
	return s.intentErr
}

// handleMaterials 接收 HTTP 响应流和请求，无返回值。设备授权按需返回。使用同一只读事务解析可用目标和资料，读取失败返回 500。
func (m *Module) handleMaterials(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 首次启用设备保护可能创建本机密钥，在打开只读快照前完成，避免占用唯一数据库连接。
	var access *draftAccess
	scope := r.Header.Get("X-Practice-Scope")
	protect := r.URL.Query().Get("protect") == "1"
	if protect || scope != "" {
		var err error
		access, err = m.accessFor(r)
		// 普通书目读取允许设备保护暂时不可用，独立页的身份复核必须明确失败，不能切到其他工作区。
		if err != nil && scope != "" {
			writeJSON(w, 503, map[string]string{"error": "暂时无法核对本机身份"})
			return
		}
		if scope != "" && (access == nil || scope != access.Scope) {
			writeJSON(w, 403, map[string]string{"error": "请回到原工作区核对资料"})
			return
		}
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取资料目录"})
		return
	}
	defer tx.Rollback()
	shelf, err := application.ReadMaterials(&Store{wb: m.Store.wb, tx: tx})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法核对资料和目标，请重试"})
		return
	}
	if !protect {
		access = nil
	}
	writeJSON(w, 200, struct {
		application.MaterialShelf
		Access *draftAccess `json:"access,omitempty"`
	}{shelf, access})
}

// handleMaterialChange 接收 HTTP 响应流和请求，无返回值。格式错误返回 400，冲突或保存失败返回 409，提交成功后才通知其他窗口。
func (m *Module) handleMaterialChange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var cmd domain.MaterialCommand
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || cmd.Material == "" {
		writeJSON(w, 400, map[string]string{"error": "资料请求格式错误"})
		return
	}
	// 本地媒体停点请求携带工作区身份。身份变更时应在拿到写锁前返回，避免把旧页面笔记写入新账号。
	// 旧版普通资料可能显式发送空标头。媒体停点和章节含本机文件版本，创建和保留该位置都要求有效身份。
	if (cmd.Value.Progress.Point != (domain.PlaybackPoint{}) || cmd.Value.Outline != nil) && r.Header.Get("X-Practice-Scope") == "" {
		writeJSON(w, 403, map[string]string{"error": "请在原工作区确认媒体停点或章节"})
		return
	}
	if r.Header.Get("X-Practice-Scope") != "" && !m.allowCardScope(w, r) {
		return
	}
	// 来源能力可能使用宿主同一数据库连接，必须在写事务前完成。只有明确确认绑定时才向原件所有者发起核验。
	if cmd.Value.Source.Repo != "" && !m.allowCodePosition(w, r, cmd) {
		return
	}
	if cmd.Value.Source.Mark != "" && !m.allowReadingMark(w, r, cmd) {
		return
	}
	at := m.now().Unix()
	// 回调接收事务仓储，返回本次修订或写入错误。关联目标在相同事务中校验，避免回收与写入之间出现竞态。
	row, err := localWrite(m.Store, func(unit *Store) (domain.MaterialRevision, error) { return application.ChangeMaterial(unit, cmd, at) })
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, row)
}

// InsertMaterialCard 接收随机新卡号与已核对的手写问答，返回牌组失效、卡号占用或存储错误。
// 与出处共用一次写事务，先按主键检查，避免写卡方法的更新分支覆盖已有用户内容。并发冲突由 SQLite 中止事务。
func (s *Store) InsertMaterialCard(id string, d domain.MaterialCardDraft) error {
	if s.tx == nil {
		return errors.New("资料制卡缺少写入事务")
	}
	if _, err := s.GetPracticeDeck(d.Deck); err != nil {
		if errors.Is(err, ErrNotFound) {
			return errors.New("牌组已删除，请重新选择")
		}
		return err
	}
	if _, err := s.GetPracticeCard(id); err == nil {
		return errors.New("卡片编号已占用，请重试")
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err := s.saveCardInTransaction(PracticeCard{ID: id, DeckID: d.Deck, Kind: "qa", Front: d.Front, Back: d.Back, SourceKind: "manual", Tags: d.Tags, Status: "active"})
	return err
}

// allowCardScope 接收响应流 w、已鉴权请求 r，返回制卡请求是否可继续处理。失败时直接写入状态和原因。
// 普通在线制卡沿用宿主鉴权。携带本机副本身份时必须在读取牌组和创建卡片前各自核对，避免切换工作区后误交。
// 设备密钥由 accessFor 通过唯一键处理并发初始化，先核对再进入写事务，防止单连接数据库自锁。
func (m *Module) allowCardScope(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Values("X-Practice-Scope") == nil {
		return true
	}
	scope := r.Header.Get("X-Practice-Scope")
	access, err := m.accessFor(r)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法核对设备授权"})
		return false
	}
	if scope == "" || access == nil || access.Scope != scope {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "请在原工作区核对制卡草稿"})
		return false
	}
	return true
}

// handleMaterialCard 接收响应流和 HTTP 请求，无返回值。禁止传入已有卡号或外部正文，格式错误返回 400，陈旧版本和提交失败返回 409。
func (m *Module) handleMaterialCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !m.allowCardScope(w, r) {
		return
	}
	var d domain.MaterialCardDraft
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "制卡请求格式错误"})
		return
	}
	// 媒体草稿来自当前浏览器内的一次性文件许可。必须携带原工作区标识，前面的校验已拒绝错误值。
	if d.Clip != (domain.MediaClip{}) && r.Header.Get("X-Practice-Scope") == "" {
		writeJSON(w, 403, map[string]string{"error": "请在原工作区确认片段"})
		return
	}
	// 工作区时间会读取复习设置。必须在开启写事务前取值，否则单连接数据库会等待当前事务释放连接。
	at := m.now().Unix()
	// 回调接收事务仓储，返回卡号或错误。新卡号由服务端分配，重试命中创建回执时会返回第一次的卡号。
	id, err := localWrite(m.Store, func(unit *Store) (string, error) {
		return application.CreateMaterialCard(unit, d, uuid.NewString(), at)
	})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]string{"id": id})
}

// MaterialByReceipt 接收关联操作号，返回所属资料号和查询错误。与撤销共用事务快照，无需额外加锁，未到达时禁止猜测资料。
func (s *Store) MaterialByReceipt(receipt string) (string, error) {
	var material string
	err := s.db().QueryRow("SELECT material FROM practice_materials WHERE id=?", receipt).Scan(&material)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return material, err
}

// handleReading 接收响应流 w 与只含操作号、资料号、父版本和行号的请求 r，无返回值。
// 重连先核对身份，再读取命令。拒绝正文、文件路径与附加字段，避免把浏览器副本误落到同步记录中。
func (m *Module) handleReading(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	access, err := m.accessFor(r)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法核对本机身份"})
		return
	}
	if scope == "" || access == nil || scope != access.Scope {
		writeJSON(w, 403, map[string]string{"error": "请回到原工作区补交阅读位置"})
		return
	}
	var mark domain.ReadingMark
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&mark) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "请检查阅读位置格式"})
		return
	}
	for _, id := range append([]string{mark.ID, mark.Material}, mark.Parents...) {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			writeJSON(w, 400, map[string]string{"error": "阅读位置标识无效"})
			return
		}
	}
	at := m.now().Unix()
	// 回调接收同一写事务内的仓储，返回确认编号和错误。并发修改由父版本校验与 SQLite 事务共同保护，失败整体回滚。
	id, err := localWrite(m.Store, func(unit *Store) (string, error) { return application.SaveReading(unit, mark, at) })
	if err != nil {
		var conflict application.ReadingConflict
		if errors.As(err, &conflict) {
			writeJSON(w, 409, map[string]string{"error": conflict.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "停点暂未确认，请保留原操作重试"})
		}
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]string{"id": id})
}

// allowCodePosition 接收响应 w、请求 r 和资料变更 c，返回是否允许沿用或绑定仓库定位。
// 只在本机明确确认后发送一个符号和相对文件名。请求不持有数据库事务，随后由资料写事务复核父版本。
func (m *Module) allowCodePosition(w http.ResponseWriter, r *http.Request, c domain.MaterialCommand) bool {
	rows, err := m.Store.MaterialRevisions(c.Material)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取资料历史失败"})
		return false
	}
	if !c.NeedsCodeCheck(rows) {
		return true
	}
	if r.URL.Query().Get("confirm") != "1" || r.Header.Get("X-Practice-Scope") == "" {
		writeJSON(w, 403, map[string]string{"error": "请在原工作区确认关联源码"})
		return false
	}
	s := c.Value.Source
	result, err := m.researchProbe(r.Context(), sourceRequest{Repo: s.Repo, Head: s.Edition, Steps: []tracePosition{{File: s.Path, Symbol: s.Symbol}}})
	if err != nil || len(result.Steps) != 1 || !result.Steps[0].Readable || result.Steps[0].Line != s.Line {
		writeJSON(w, 409, map[string]string{"error": "无法核对本机文件、提交版本或函数位置，请重新定位"})
		return false
	}
	return true
}
