// 只为版本化增量增加 S3 条件创建。对象路径与请求签名由内核对象客户端生成，不在宿主维护另一份签名实现。
package syncer

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/objstore"
	wb "github.com/tp-life/workbench/syncer"
)

// logProbeCache 只在当前对象后端缓存最近一次成功核对的桶与前缀。不得将凭据、探测状态或代理选择写入同步或备份。
type logProbeCache struct {
	mu          sync.Mutex
	destination string
	until       time.Time
}

// datasetS3 将一次操作的配置固定在同一个后端，避免核对旧桶后使用刚修改的配置写入新桶。
type datasetS3 struct {
	*wb.S3Backend
	cfg   store.SyncSettings
	probe *logProbeCache
	proxy objstore.ProxyResolver
}

// newDatasetS3 接收 cfg（本次同步设置）、probe（进程内能力缓存）及 proxy（可选代理解析器）。
// 返回私有桶适配器或内核配置错误。构造时不联网，也不改变现有读取、删除和普通上传路径。
func newDatasetS3(cfg store.SyncSettings, probe *logProbeCache, proxy objstore.ProxyResolver) (*datasetS3, error) {
	be, err := wb.NewS3Backend(cfg)
	if err != nil {
		return nil, err
	}
	return &datasetS3{S3Backend: be, cfg: cfg, probe: probe, proxy: proxy}, nil
}

// logUpload 保存一次发布所需的签名器、私有前缀和传输器。请求结束后释放连接，不在引擎中保存密钥。
type logUpload struct {
	client    *objstore.Client
	prefix    string
	transport *http.Transport
}

// newLogUpload 接收 ctx（context.Context），返回与当前私有桶配置相同的签名和传输环境或配置错误。
// 面板代理只用于公网目标。连接和响应头等待均设上限，整个操作的时限由调用上下文控制。
func (b *datasetS3) newLogUpload(ctx context.Context) (*logUpload, error) {
	cfg := b.cfg
	client, err := objstore.New(objstore.Config{Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket, AccessKey: cfg.AccessKey, SecretKey: cfg.SecretKey, PathStyle: cfg.PathStyle})
	if err != nil {
		return nil, errLogUpload
	}
	prefix := strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	if prefix != "" {
		prefix += "/"
	}
	endpoint, err := url.Parse(client.ObjectURL(prefix))
	if err != nil || endpoint.Host == "" {
		return nil, errLogUpload
	}
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: time.Minute,
		IdleConnTimeout: time.Minute, ForceAttemptHTTP2: true,
	}
	if proxy := logProxy(ctx, endpoint.Hostname(), b.proxy); proxy != nil {
		tr.Proxy = http.ProxyURL(proxy)
	}
	return &logUpload{client: client, prefix: prefix, transport: tr}, nil
}

// logProxy 接收 ctx（上下文）、host（目标主机名）及 resolve（宿主代理解析函数）。
// 返回可用代理地址；未配置、本地地址、解析超时或无效时返回 nil，由直连接管，不向代理发送本机目标。
func logProxy(ctx context.Context, host string, resolve objstore.ProxyResolver) *url.URL {
	if resolve == nil {
		return nil
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			return nil
		}
	} else if !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal") {
		return nil
	}
	// 代理是可选路径，不能在其不可用时耗尽同步请求的剩余时间。
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	address, err := resolve(check)
	address = strings.TrimSpace(address)
	if err != nil || address == "" {
		return nil
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	proxy, err := url.Parse(address)
	if err != nil || proxy.Host == "" {
		return nil
	}
	return proxy
}

// putOnce 接收 ctx（context.Context）、key（物理键）、body（待写字节）与 mime（内容类型）。
// 返回 HTTP 状态或脱敏的传输错误。请求在签名前声明仅当目标不存在时创建，不能随重定向转交授权头。
func (u *logUpload) putOnce(ctx context.Context, key string, body []byte, mime string) (int, error) {
	if mime == "" {
		mime = "application/octet-stream"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.client.ObjectURL(u.prefix+strings.TrimLeft(key, "/")), bytes.NewReader(body))
	if err != nil {
		return 0, errLogUpload
	}
	req.Header.Set("Content-Type", mime)
	req.Header.Set("If-None-Match", "*")
	u.client.Sign(req, body)
	resp, err := u.transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, errLogUpload
	}
	defer resp.Body.Close()
	// 只读取少量响应以便复用连接。错误体可能含桶名或签名上下文，不能写入同步状态。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

// logCreated 接收 status（HTTP 状态码），返回服务是否确认已经落盘，无错误。
// 202 仅表示受理，不能用来清空本机待同步队列。
func logCreated(status int) bool {
	return status == http.StatusOK || status == http.StatusCreated || status == http.StatusNoContent
}

// ensureConditional 接收 ctx（操作上下文）与 u（当前上传连接），返回能力验证或网络错误。
// 使用独立随机探测对象验证重复创建确实被拒绝。不能拿用户日志试探忽略条件头的兼容服务。
func (b *datasetS3) ensureConditional(ctx context.Context, u *logUpload) error {
	destination := u.client.ObjectURL(u.prefix)
	b.probe.mu.Lock()
	verified := b.probe.destination == destination && time.Now().Before(b.probe.until)
	b.probe.mu.Unlock()
	if verified {
		return nil
	}
	// 不持锁联网。并行请求各自使用随机键，只有明确的首次成功和二次拒绝才缓存结果。
	key := ".probe/conditional-" + uuid.NewString()
	body := []byte("create-only")
	status, err := u.putOnce(ctx, key, body, "text/plain")
	if err != nil {
		return err
	}
	if !logCreated(status) {
		if status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented {
			return errConditionalLog
		}
		return errLogUpload
	}
	// 仅删除自己刚创建的探测对象。调用者取消后最多额外等待五秒，避免持久遗留无业务内容的探测对象。
	// 清理闭包无参数和返回值。清理失败只遗留随机探测标记，不能改为删除目录或真实日志。
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = b.Delete(cleanup, key)
	}()
	status, err = u.putOnce(ctx, key, body, "text/plain")
	if err != nil {
		return err
	}
	if status != http.StatusPreconditionFailed {
		if status >= 200 && status < 300 || status == http.StatusNotImplemented || status == http.StatusMethodNotAllowed {
			return errConditionalLog
		}
		return errLogUpload
	}
	b.probe.mu.Lock()
	b.probe.destination = destination
	b.probe.until = time.Now().Add(time.Hour)
	b.probe.mu.Unlock()
	return nil
}

// direct 在代理传输失败后切换到独立直连传输器，无参数、返回值或错误。
// 已发过请求的传输器不能直接修改代理配置，切换前释放旧连接。
func (u *logUpload) direct() {
	u.transport.CloseIdleConnections()
	u.transport = u.transport.Clone()
	u.transport.Proxy = nil
}

// close 释放当前传输器的空闲连接，无参数、返回值或错误。延迟调用时需要取到切换后的实例。
func (u *logUpload) close() { u.transport.CloseIdleConnections() }

// CreateLog 接收 ctx（同步上下文）、key（已隔离的物理日志键）、body（密文）和 mime（内容类型）。
// 返回条件创建、同序号冲突或网络错误。请求未收到成功响应时先读回对象，绝不退回普通覆盖 PUT。
func (b *datasetS3) CreateLog(ctx context.Context, key string, body []byte, mime string) error {
	// 限制一次增量上传和异常重试的总时间，防止上传停滞长期占用同步互斥区。
	op, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	u, err := b.newLogUpload(op)
	if err != nil {
		return err
	}
	defer u.close()
	if err = b.ensureConditional(op, u); err != nil {
		// 代理传输失败时以新的随机键重新探测，不能把第一次的响应丢失误认为已经证明条件生效。
		if err != errLogUpload || u.transport.Proxy == nil || op.Err() != nil {
			return err
		}
		u.direct()
		if err = b.ensureConditional(op, u); err != nil {
			return err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, sendErr := u.putOnce(op, key, body, mime)
		if sendErr == nil && logCreated(status) {
			return nil
		}
		if op.Err() != nil {
			return op.Err()
		}
		// 412 表示有人已占用该路径。409、超时或服务端故障也可能出现在对象已落盘但响应丢失之后。
		if status == http.StatusNotImplemented || status == http.StatusMethodNotAllowed {
			return errConditionalLog
		}
		if sendErr == nil && status != http.StatusPreconditionFailed && status != http.StatusConflict && status < 500 && status != http.StatusRequestTimeout {
			return errLogUpload
		}
		found, readErr := confirmLog(op, b.S3Backend, key, body)
		if readErr != nil || found {
			return readErr
		}
		if status == http.StatusPreconditionFailed {
			return errLogRead
		}
		// 对象明确不存在时只重试一次。代理连接失败的下一次走直连，每次都重新签名并保留创建条件。
		if sendErr != nil && u.transport.Proxy != nil {
			u.direct()
		}
	}
	return errLogUpload
}
