// Anki 卡包适配器在专用内存数据库中读取普通表，只投影题面、牌组与兼容性信息。绝不挂载业务库或执行文件提供的 SQL。
package practice

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"dashbord/modules/practice/domain"
	"github.com/klauspost/compress/zstd"
	"modernc.org/sqlite"
	"modernc.org/sqlite/vfs"
)

const invalidAnki = domain.ExchangeIssue("卡包损坏、加密或格式不受支持，请从 Anki 重新导出 .apkg")
const bigAnki = domain.ExchangeIssue("卡包最多 16 MiB，数据库展开后最多 32 MiB、500 条笔记，请按牌组分批导出并取消媒体")

// ankiDatabase 接收网络传输的 Base64，返回校验后的数据库字节、媒体项数或容量和格式错误。
// 新版中的旧库通常只包含升级提示，禁止在新版数据损坏时静默回退。媒体只计数，不展开也不读取外部路径。
func ankiDatabase(encoded string) ([]byte, int, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(16<<20) {
		return nil, 0, bigAnki
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) > 16<<20 {
		return nil, 0, invalidAnki
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > 4096 {
		return nil, 0, invalidAnki
	}
	files := map[string]*zip.File{}
	media := 0
	for _, f := range z.File {
		if files[f.Name] != nil || !f.Mode().IsRegular() || f.Flags&1 != 0 {
			return nil, 0, invalidAnki
		}
		switch f.Name {
		case "collection.anki2", "collection.anki21", "collection.anki21b", "media", "meta":
		default:
			if _, err := strconv.ParseUint(f.Name, 10, 32); err != nil {
				return nil, 0, invalidAnki
			}
			media++
		}
		files[f.Name] = f
	}
	// read 接收内部固定条目和解压上限，返回完整内容或读取错误。读至结尾使 ZIP 校验生效，文件声明的长度不代替实际限制。
	read := func(f *zip.File, maxSize int64) ([]byte, error) {
		if f == nil {
			return nil, invalidAnki
		}
		if f.UncompressedSize64 > uint64(maxSize) {
			return nil, bigAnki
		}
		rd, err := f.Open()
		if err != nil {
			return nil, invalidAnki
		}
		defer rd.Close()
		data, err := io.ReadAll(io.LimitReader(rd, maxSize+1))
		if err != nil || uint64(len(data)) != f.UncompressedSize64 {
			return nil, invalidAnki
		}
		return data, nil
	}
	version := 1
	if files["collection.anki21"] != nil {
		version = 2
	}
	if files["collection.anki21b"] != nil {
		version = 3
	}
	if files["meta"] != nil {
		meta, err := read(files["meta"], 64)
		if err != nil || len(meta) != 2 || meta[0] != 8 || int(meta[1]) != version {
			return nil, 0, domain.ExchangeIssue("卡包版本与数据库不符，请核对 Anki 导出版本")
		}
	}
	name := []string{"", "collection.anki2", "collection.anki21", "collection.anki21b"}[version]
	data, err := read(files[name], 32<<20)
	if err != nil {
		return nil, 0, err
	}
	if version == 3 {
		// 限制窗口、并发度和实际输出，避免压缩数据声明极大窗口而提前分配内存。
		rd, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(32<<20))
		if err != nil {
			return nil, 0, invalidAnki
		}
		defer rd.Close()
		data, err = io.ReadAll(io.LimitReader(rd, (32<<20)+1))
		if err != nil {
			return nil, 0, invalidAnki
		}
		if len(data) > 32<<20 {
			return nil, 0, bigAnki
		}
	}
	if len(data) < 512 || !bytes.HasPrefix(data, []byte("SQLite format 3\x00")) {
		return nil, 0, invalidAnki
	}
	// Anki 导出的是已检查点化的单文件快照，只读副本不能寻找原设备 WAL。仅修改临时副本的读写模式字节。
	if data[18] == 2 && data[19] == 2 {
		data[18], data[19] = 1, 1
	}
	return data, media, nil
}

// ankiNames 保存文件内部的显示名，不使用原始数字标识在本地寻找目标。
type ankiNames struct {
	Decks, Models map[int64]string
	Fields        map[int64][]string
}

// ankiRows 接收限定上下文、独立内存连接、固定查询和行处理函数，返回取消、读取或行处理错误。单连接不交叉保留游标。
func ankiRows(ctx context.Context, c *sql.Conn, query string, visit func(*sql.Rows) error) error {
	rows, err := c.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ankiLabels 接收限时上下文和隔离连接，返回新旧牌组、模型与可读字段名或错误。旧版模板 JSON 只读取名称，其他指令全部忽略。
func ankiLabels(ctx context.Context, c *sql.Conn) (ankiNames, error) {
	names := ankiNames{map[int64]string{}, map[int64]string{}, map[int64][]string{}}
	var modern bool
	if err := c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='decks')").Scan(&modern); err != nil {
		return names, err
	}
	if modern {
		for table, target := range map[string]map[int64]string{"decks": names.Decks, "notetypes": names.Models} {
			// 表名只取固定集合。逐行读取编号和显示名并截断，避开依赖外部排序器的索引。
			err := ankiRows(ctx, c, "SELECT id,name FROM main."+table+" NOT INDEXED LIMIT 2048", func(rows *sql.Rows) error {
				var id int64
				var name string
				if err := rows.Scan(&id, &name); err != nil {
					return err
				}
				target[id] = truncateRunes(strings.ReplaceAll(name, "\x1f", "::"), 128)
				return nil
			})
			if err != nil {
				return names, err
			}
		}
		// 部分现代字段表使用 Anki 专用排序器，驱动不支持时保留序号供手动映射，不在宿主全局安装排序器。
		// 字段名仅用于帮助选列。只读取有效的序号，缺列继续显示序号，不改变实际列的相对位置。
		_ = ankiRows(ctx, c, "SELECT ntid,ord,name FROM main.fields NOT INDEXED LIMIT 8192", func(rows *sql.Rows) error {
			var id int64
			var ord int
			var name string
			if err := rows.Scan(&id, &ord, &name); err != nil {
				return err
			}
			if ord >= 0 && ord < 64 && names.Models[id] != "" {
				for len(names.Fields[id]) <= ord {
					names.Fields[id] = append(names.Fields[id], "")
				}
				names.Fields[id][ord] = truncateRunes(name, 64)
			}
			return nil
		})
		return names, nil
	}
	var decks, models string
	if err := c.QueryRowContext(ctx, "SELECT decks,models FROM main.col NOT INDEXED LIMIT 1").Scan(&decks, &models); err != nil {
		return names, err
	}
	for _, group := range []struct {
		raw    string
		target map[int64]string
	}{{decks, names.Decks}, {models, names.Models}} {
		var meta map[int64]struct {
			Name   string `json:"name"`
			Fields []struct {
				Name string `json:"name"`
			} `json:"flds"`
		}
		if json.Unmarshal([]byte(group.raw), &meta) != nil {
			return names, invalidAnki
		}
		for id, entry := range meta {
			group.target[id] = truncateRunes(entry.Name, 128)
			for i, field := range entry.Fields {
				if i >= 64 {
					break
				}
				names.Fields[id] = append(names.Fields[id], truncateRunes(field.Name, 64))
			}
		}
	}
	return names, nil
}

// readAnki 接收请求上下文、卡包和映射，返回笔记、忽略的媒体文件数和错误。仅在内存数据库中运行固定只读查询，超时中止。
// 按笔记合并多个卡面，不将挖空的兄弟卡重复导入；多模板反向卡与排期只供兼容性提示。
func readAnki(parent context.Context, encoded string, mapping *cardColumns) ([]domain.IncomingCard, int, error) {
	data, media, err := ankiDatabase(encoded)
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	// 将本次上传映射为唯一只读内存文件。驱动的 Deserialize 在部分平台关闭时会错误释放内存，
	// 查询显式限定 main，只解析本次上传的 Anki 格式表，避免同名临时表遮蔽。
	// 虚拟文件系统让 Go 持有全部字节，并在专用连接关闭后立即注销，不创建临时磁盘文件。
	name, fs, err := vfs.New(fstest.MapFS{"collection.anki2": &fstest.MapFile{Data: data, Mode: 0400}})
	if err != nil {
		return nil, 0, invalidAnki
	}
	defer fs.Close()
	db, err := sql.Open("sqlite", "file:collection.anki2?mode=ro&immutable=1&vfs="+name)
	if err != nil {
		return nil, 0, invalidAnki
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, 0, invalidAnki
	}
	defer c.Close()
	if _, err = sqlite.Limit(c, 0, 4<<20); err != nil {
		return nil, 0, invalidAnki
	}
	if _, err = c.ExecContext(ctx, "PRAGMA trusted_schema=OFF; PRAGMA query_only=ON; PRAGMA temp_store=MEMORY; PRAGMA mmap_size=0"); err != nil {
		return nil, 0, invalidAnki
	}
	var unsafe bool
	if err = c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type IN ('view','trigger') OR (type='table' AND (upper(sql) NOT LIKE 'CREATE TABLE %' OR upper(sql) LIKE '%GENERATED%' OR upper(sql) LIKE '% AS (%')))`).Scan(&unsafe); err != nil || unsafe {
		return nil, 0, invalidAnki
	}
	names, err := ankiLabels(ctx, c)
	if err != nil {
		return nil, 0, invalidAnki
	}
	type info struct {
		deck             int64
		count            int
		scheduled, mixed bool
	}
	byNote := map[int64]info{}
	count := 0
	// 每行仅汇总笔记所属牌组与学习状态。禁止转移原始评分、复习间隔或设备时间。
	err = ankiRows(ctx, c, "SELECT nid,did,type,queue,reps FROM main.cards NOT INDEXED LIMIT 10001", func(r *sql.Rows) error {
		count++
		if count > 10000 {
			return bigAnki
		}
		var nid, did int64
		var kind, queue, reps int
		if err := r.Scan(&nid, &did, &kind, &queue, &reps); err != nil {
			return err
		}
		v := byNote[nid]
		v.mixed = v.mixed || v.count > 0 && v.deck != did
		v.deck = did
		v.count++
		v.scheduled = v.scheduled || kind != 0 || queue != 0 || reps != 0
		byNote[nid] = v
		return nil
	})
	if err != nil {
		return nil, 0, invalidAnki
	}
	var out []domain.IncomingCard
	size := 0
	// 每行读取未经模板渲染的原始字段，转换为纯文本。限制字段总量，避免大量空字段引发内存膨胀。
	err = ankiRows(ctx, c, "SELECT id,mid,tags,flds FROM main.notes NOT INDEXED LIMIT 501", func(r *sql.Rows) error {
		var id, mid int64
		var tags, raw string
		if err := r.Scan(&id, &mid, &tags, &raw); err != nil {
			return err
		}
		size += len(tags) + len(raw)
		if size > 4<<20 || len(out) >= 500 || strings.Count(raw, "\x1f") >= 64 {
			return bigAnki
		}
		if !utf8.ValidString(raw+tags) || strings.ContainsRune(raw+tags, 0) {
			return invalidAnki
		}
		fields := strings.Split(raw, "\x1f")
		info := byNote[id]
		note := domain.IncomingCard{Deck: names.Decks[info.deck], Model: names.Models[mid], Scheduled: info.scheduled, Siblings: info.count}
		if info.mixed {
			note.Deck = "多个来源牌组"
		}
		if info.count == 0 {
			note.Issue = "笔记没有对应卡片"
		}
		for i := range fields {
			label := "字段 " + strconv.Itoa(i+1)
			if i < len(names.Fields[mid]) && names.Fields[mid][i] != "" {
				label = names.Fields[mid][i]
			}
			note.Fields = append(note.Fields, label)
		}
		note.Tags = strings.Fields(tags)
		note.Kind = ankiCardKind(note.Model)
		m := cardColumns{Front: 1}
		if len(fields) > 1 {
			m.Back = 2
		}
		if mapping != nil {
			m = *mapping
		}
		out = append(out, mapNote(fields, m, true, note))
		return nil
	})
	if err == bigAnki {
		return nil, 0, bigAnki
	}
	if err != nil {
		return nil, 0, invalidAnki
	}
	return out, media, nil
}
