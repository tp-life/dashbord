// 仅用于验证固定课程用例的受控样本。此文件不打包到课程，不读取或执行任何学习者输入。
package main

import (
	"container/list"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// record 保存单个键值和过期边界，快照按访问次序编码，不含运行态指针。
type record struct {
	Key, Value string
	Expires    int64
}

// Cache 以同一把锁保护键索引与访问顺序，避免读命中移动节点时与淘汰交错。
type Cache struct {
	mu    sync.Mutex
	limit int
	items map[string]*list.Element
	order *list.List
}

// NewCache 接收正容量，返回独立实例，无外部错误。
func NewCache(capacity int) *Cache {
	return &Cache{limit: capacity, items: map[string]*list.Element{}, order: list.New()}
}

// put 接收完整条目，在持锁或尚未发布的实例上更新索引和顺序，无返回值。已有键先移除以免重复计数。
func (c *Cache) put(r record) {
	if old := c.items[r.Key]; old != nil {
		c.order.Remove(old)
	}
	c.items[r.Key] = c.order.PushFront(r)
	if c.order.Len() > c.limit {
		old := c.order.Back()
		delete(c.items, old.Value.(record).Key)
		c.order.Remove(old)
	}
}

// Set 接收键值及绝对过期秒，原子替换条目，无返回值。
func (c *Cache) Set(key, value string, expires int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.put(record{key, value, expires})
}

// Get 接收键和逻辑秒数，返回值与存在性。到达期限时同时清理索引和队列，避免失效条目继续占用容量。
func (c *Cache) Get(key string, now int64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.items[key]
	if el == nil {
		return "", false
	}
	r := el.Value.(record)
	if r.Expires != 0 && now >= r.Expires {
		delete(c.items, key)
		c.order.Remove(el)
		return "", false
	}
	c.order.MoveToFront(el)
	return r.Value, true
}

// Delete 接收键，幂等删除，无返回值。缺失键无需修改队列。
func (c *Cache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.items[key]; el != nil {
		delete(c.items, key)
		c.order.Remove(el)
	}
}

// Increment 接收计数键，在同一个临界区执行读改写，无返回值。样本只使用十进制整数，缺失时从零开始。
func (c *Cache) Increment(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	if el := c.items[key]; el != nil {
		n, _ = strconv.Atoi(el.Value.(record).Value)
	}
	c.put(record{key, strconv.Itoa(n + 1), 0})
}

// Dump 无参数，返回从旧到新的快照。记录只含可编码的基础值，序列化不可能遇到循环引用。
func (c *Cache) Dump() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	rows := []record{}
	for el := c.order.Back(); el != nil; el = el.Prev() {
		rows = append(rows, el.Value.(record))
	}
	data, _ := json.Marshal(rows)
	return data
}

// Restore 接收快照字节，返回解码或完整性错误。先建立候选状态再一次替换，任何错误都保留原数据。
func (c *Cache) Restore(data []byte) error {
	var rows []record
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	next := NewCache(c.limit)
	for _, r := range rows {
		next.put(r)
	}
	if len(next.items) != len(rows) {
		return errors.New("容量或键冲突")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items, c.order = next.items, next.order
	return nil
}

// ServeHTTP 接收内存请求与响应记录器，按教学协议回复，无返回值。正文读取错误与超长输入拒绝写入。
func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/kv/")
	switch r.Method {
	case "PUT":
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		c.Set(key, string(data), 0)
		w.WriteHeader(204)
	case "GET":
		v, ok := c.Get(key, 0)
		if !ok {
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, v)
	case "DELETE":
		c.Delete(key)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}
