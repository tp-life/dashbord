package localmodels

import (
	"container/list"
	"sync"
)

// clipLRU 按字节预算限制本机语音缓存，缓存可重建且不同步。
type clipLRU struct {
	mu      sync.Mutex
	maxSize int
	size    int
	ll      *list.List
	items   map[string]*list.Element
}

// clipEntry 保存音频缓存键和只读音频字节。
type clipEntry struct {
	key string
	val []byte
}

// newClipLRU 根据字节上限整数 maxBytes 创建内存音频缓存，返回新缓存，无错误。
func newClipLRU(maxBytes int) *clipLRU {
	return &clipLRU{
		maxSize: maxBytes,
		ll:      list.New(),
		items:   map[string]*list.Element{},
	}
}

// get 用字符串 key 读取并提升最近使用顺序，返回音频字节和命中标记，未命中不报错。
func (c *clipLRU) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*clipEntry).val, true
	}
	return nil, false
}

// put 将字节切片 val 放到字符串键 key，超出总预算时逐出最久未用片段。无返回值，空片段和超大片段跳过。
func (c *clipLRU) put(key string, val []byte) {
	if len(val) == 0 || len(val) > c.maxSize {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*clipEntry)
		c.size -= len(ent.val)
		ent.val = val
		c.size += len(val)
		c.ll.MoveToFront(el)
	} else {
		el := c.ll.PushFront(&clipEntry{key: key, val: val})
		c.items[key] = el
		c.size += len(val)
	}
	for c.size > c.maxSize {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*clipEntry)
		c.size -= len(ent.val)
		delete(c.items, ent.key)
		c.ll.Remove(back)
	}
}

// clear 无参数，在缓存锁内释放全部片段引用，无返回值和错误。
func (c *clipLRU) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	c.items = map[string]*list.Element{}
	c.size = 0
}
