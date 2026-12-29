// 在本机模拟只创建协议，使用固定的请求顺序复现预检后占位和响应丢失，不需要真实桶或并行压测。
package syncer

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/store"
)

// logBucket 在服务端保留首份内容。按请求序号注入并发占位、响应故障或兼容服务忽略条件的行为。
type logBucket struct {
	t              *testing.T
	mu             sync.Mutex
	ignore         bool
	objects        map[string]string
	probes, writes int
}

// ServeHTTP 接收 w（HTTP 响应）与 r（对象请求），无返回值。路径错误、缺少条件或签名遗漏时记录测试错误。
// HTTP 处理与测试线程共用对象表，持锁覆盖检查和创建，模拟同一物理对象的原子操作。
func (b *logBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key, ok := strings.CutPrefix(r.URL.Path, "/bucket/team/")
	if !ok {
		b.t.Errorf("错误的桶或前缀 %q", r.URL.Path)
		w.WriteHeader(400)
		return
	}
	value, present := b.objects[key]
	probe := strings.HasPrefix(key, ".probe/conditional-")
	switch r.Method {
	case http.MethodHead, http.MethodGet:
		if !present {
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, value)
	case http.MethodDelete:
		if !probe || !present {
			b.t.Errorf("误删对象 %q", key)
			w.WriteHeader(403)
			return
		}
		delete(b.objects, key)
		w.WriteHeader(204)
	case http.MethodPut:
		if r.Header.Get("If-None-Match") != "*" || !strings.Contains(r.Header.Get("Authorization"), "if-none-match") {
			b.t.Error("缺少已签名的创建条件")
			w.WriteHeader(400)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			b.t.Error(err)
			w.WriteHeader(400)
			return
		}
		if probe {
			b.probes++
		} else {
			b.writes++
			switch key {
			case datasetRoot + "sync/a/logs/self/00000001.enc":
				// 两次 HEAD 都查空，另一个写入者在真正创建前抢到了这个位置。
				b.objects[key] = "different"
				w.WriteHeader(412)
				return
			case datasetRoot + "sync/a/logs/self/00000002.enc":
				// 模拟网关替换已提交请求的成功响应，调用方必须核对密文。
				b.objects[key] = string(data)
				w.WriteHeader(502)
				return
			case datasetRoot + "sync/a/logs/self/00000003.enc":
				if b.writes == 3 {
					w.WriteHeader(409)
					return
				}
			default:
				b.t.Errorf("写入了意外位置 %q", key)
			}
		}
		if present && !b.ignore {
			w.WriteHeader(412)
			return
		}
		b.objects[key] = string(data)
		w.WriteHeader(200)
	default:
		w.WriteHeader(405)
	}
}

// TestLogConditionalCreate 接收 t（*testing.T），无返回值。遗漏条件、错误重试、误清理或兼容服务发生真实写入时失败。
func TestLogConditionalCreate(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		bucket := &logBucket{t: t, ignore: ignore, objects: map[string]string{}}
		server := httptest.NewServer(bucket)
		cfg := store.SyncSettings{Endpoint: server.URL, PathStyle: true, Bucket: "bucket", Prefix: " /team/ ", AccessKey: "test", SecretKey: "test"}
		be, err := newDatasetS3(cfg, &logProbeCache{}, nil)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		// write 接收 seq（补齐的设备序号字符串），返回发布结果，直接走与生产相同的预检和条件创建。
		write := func(seq string) error {
			key := "sync/a/logs/self/" + seq + ".enc"
			return publishLog(t.Context(), be, key, datasetRoot+key, []byte("payload"), "")
		}
		first := write("00000001")
		if !ignore {
			for _, seq := range []string{"00000002", "00000003", "00000003"} {
				if err := write(seq); err != nil {
					t.Errorf("写入或回读 %s 失败 %v", seq, err)
				}
			}
		}
		// 关闭服务并等待所有处理函数退出后再核对计数，避免与清理回调竞争。
		server.Close()
		if bucket.probes != 2 {
			t.Errorf("条件能力探测次数异常 %d", bucket.probes)
		}
		if ignore {
			if !errors.Is(first, errConditionalLog) || bucket.writes != 0 || len(bucket.objects) != 0 {
				t.Errorf("忽略条件仍然写入或探测未清理 %v %+v", first, bucket.objects)
			}
			continue
		}
		if !errors.Is(first, errLogCollision) || bucket.objects[datasetRoot+"sync/a/logs/self/00000001.enc"] != "different" {
			t.Errorf("并发占位未保留 %v", first)
		}
		if bucket.writes != 4 || len(bucket.objects) != 3 {
			t.Errorf("重试次数错误或探测未清理 %d %+v", bucket.writes, bucket.objects)
		}
	}
}
