// 生成无媒体、无复习历史的 Anki 兼容卡包。仅输出本模块定义的固定模板，所有用户字段均为参数化数据。
package practice

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
)

// 所有表显式限定在本次内存卡包的 main 库。notes 是 Anki 卡面格式，和工作台笔记没有数据关联。每次导出独占新建内存连接，无并发写入或外部依赖。
const ankiSchema = `
CREATE TABLE main.col(id INTEGER PRIMARY KEY,crt INTEGER,mod INTEGER,scm INTEGER,ver INTEGER,dty INTEGER,usn INTEGER,ls INTEGER,conf TEXT,models TEXT,decks TEXT,dconf TEXT,tags TEXT);
CREATE TABLE main.notes(id INTEGER PRIMARY KEY,guid TEXT,mid INTEGER,mod INTEGER,usn INTEGER,tags TEXT,flds TEXT,sfld INTEGER,csum INTEGER,flags INTEGER,data TEXT);
CREATE TABLE main.cards(id INTEGER PRIMARY KEY,nid INTEGER,did INTEGER,ord INTEGER,mod INTEGER,usn INTEGER,type INTEGER,queue INTEGER,due INTEGER,ivl INTEGER,factor INTEGER,reps INTEGER,lapses INTEGER,left INTEGER,odue INTEGER,odid INTEGER,flags INTEGER,data TEXT);
CREATE TABLE main.revlog(id INTEGER PRIMARY KEY,cid INTEGER,usn INTEGER,ease INTEGER,ivl INTEGER,lastIvl INTEGER,factor INTEGER,time INTEGER,type INTEGER);
CREATE TABLE main.graves(usn INTEGER,oid INTEGER,type INTEGER);
`

// ankiModels 接收固定模板版本秒数，返回普通问答及挖空的兼容模型 JSON。仅编码基础常量，无外部错误。
func ankiModels(now int64) string {
	models := map[int]any{}
	for i, kind := range []string{"Basic", "Cloze", "Concept"} {
		id := 1730000010000 + i
		cloze := 0
		q, a := "{{Front}}", "{{FrontSide}}<hr>{{Back}}"
		if i == 1 {
			cloze = 1
			q = "{{cloze:Front}}"
			a = "{{cloze:Front}}<br>{{Back}}"
		}
		var fields []any
		for j, name := range []string{"Front", "Back"} {
			fields = append(fields, map[string]any{"name": name, "ord": j, "sticky": false, "rtl": false, "font": "Arial", "size": 20, "media": []string{}})
		}
		template := map[string]any{"name": "Card", "ord": 0, "qfmt": q, "afmt": a, "bqfmt": "", "bafmt": "", "did": nil}
		models[id] = map[string]any{"id": id, "name": "Practice " + kind, "mod": now, "type": cloze, "usn": -1, "sortf": 0, "did": 1, "tmpls": []any{template}, "flds": fields, "css": ".card { font: 20px sans-serif; text-align: left; } .cloze { font-weight: bold; color: #2887cc; }", "latexPre": "", "latexPost": "", "latexsvg": false, "req": []any{[]any{0, "all", []int{0}}}}
	}
	raw, _ := json.Marshal(models)
	return string(raw)
}

// writeAnki 接收请求上下文和明确勾选的普通卡，返回兼容版卡包字节或导出错误。统一使用匿名牌组，不传播私人牌组名和内部编号。
func writeAnki(parent context.Context, cards []PracticeCard) ([]byte, error) {
	if len(cards) == 0 || len(cards) > 500 {
		return nil, bigAnki
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	// 一个事务内构造独立卡库，任何一张无法编码都不交付半个文件；提交成功后才获取内存中的数据库镜像。
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, ankiSchema); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	deck := `{"1":{"id":1,"name":"Practice","mod":0,"usn":-1,"desc":"","dyn":0,"collapsed":false,"browserCollapsed":false,"conf":1,"extendNew":0,"extendRev":0,"newToday":[0,0],"lrnToday":[0,0],"revToday":[0,0],"timeToday":[0,0]}}`
	if _, err = tx.ExecContext(ctx, `INSERT INTO main.col VALUES(1,?,?,?,11,0,0,0,'{"schedVer":2,"curDeck":1,"activeDecks":[1]}',?,?,'{}','{}')`, now, now*1000, now*1000, ankiModels(now), deck); err != nil {
		return nil, err
	}
	n := 0
	for i, card := range cards {
		if card.SourceKind == "interview" || card.Status == "withdrawn" || strings.ContainsAny(card.Front+card.Back, "\x00\x1f") {
			return nil, domain.ExchangeIssue("该范围含私密、已收回或不能编码的卡片")
		}
		id := now*1000 + int64(i)
		model := 1730000010000
		ords := []int{1}
		if card.Kind == "cloze" {
			model++
			ords = ParseClozeIndices(card.Front)
		} else if card.Kind == "concept" {
			model += 2
		}
		front := ankiField(card.Front)
		body := front + "\x1f" + ankiField(card.Back)
		// 外部笔记标识稳定但不可直接用作工作台卡号，避免相同卡面在不同副本之间互相覆盖。
		key := sha256.Sum256([]byte("practice.anki.v1/" + card.ID))
		guid := hex.EncodeToString(key[:8])
		if _, err = tx.ExecContext(ctx, `INSERT INTO main.notes VALUES(?,?,?,?,-1,?,?,?,0,0,'')`, id, guid, model, now, " "+ankiTags(card.Tags)+" ", body, front); err != nil {
			return nil, err
		}
		for _, blank := range ords {
			n++
			if blank < 1 || blank > 65535 || n > 10000 {
				return nil, domain.ExchangeIssue("挖空序号或卡面数量超过卡包限制")
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO main.cards VALUES(?,?,1,?,?,-1,0,0,?,0,0,0,0,0,0,0,0,'')`, now*1000+int64(n), id, blank-1, now, n); err != nil {
				return nil, err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	var data []byte
	// 只序列化本次临时连接，不读取用户数据库或任何外部文件，驱动错误交给上层处理。
	if err = c.Raw(func(driver any) error {
		var e error
		data, e = driver.(interface{ Serialize() ([]byte, error) }).Serialize()
		return e
	}); err != nil {
		return nil, err
	}
	if len(data) > 32<<20 {
		return nil, bigAnki
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, entry := range []struct {
		name string
		data []byte
	}{{"collection.anki2", data}, {"media", []byte("{}")}} {
		w, err := z.Create(entry.name)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(entry.data); err != nil {
			return nil, err
		}
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > 16<<20 {
		return nil, bigAnki
	}
	return buf.Bytes(), nil
}
