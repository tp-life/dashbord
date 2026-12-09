package core

import (
	"bytes"
	"hash/fnv"
	"log"
	"net/http"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// Idempotency-Key support for writes (POST/PUT/PATCH/DELETE). The phone's offline outbox sends a
// key with every queued request; a retry of a request that already succeeded gets the stored reply
// (header Idempotent-Replayed: true) instead of being executed twice. Requests without the header
// are untouched. Only 2xx replies are stored: errors are either final for the client anyway or
// transient and worth retrying.

const (
	idempotencyHeader   = "Idempotency-Key"
	idempotencyReplayed = "Idempotent-Replayed"
	maxIdempotentBody   = 1 << 20
	maxIdempotencyKey   = 128
	minIdempotencyKey   = 8
)

type idempotency struct {
	st        *store.Store
	locks     [64]sync.Mutex // striped by key hash: serializes concurrent repeats of one key
	mu        sync.Mutex
	lastPurge time.Time
}

func validIdempotencyKey(k string) bool {
	if len(k) < minIdempotencyKey || len(k) > maxIdempotencyKey {
		return false
	}
	for i := 0; i < len(k); i++ {
		if c := k[i]; c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func isWrite(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// captureWriter tees the response so it can be stored after the handler ran.
type captureWriter struct {
	http.ResponseWriter
	status   int
	buf      bytes.Buffer
	overflow bool
}

func (c *captureWriter) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if !c.overflow {
		if c.buf.Len()+len(b) > maxIdempotentBody {
			c.overflow = true
			c.buf.Reset()
		} else {
			c.buf.Write(b)
		}
	}
	return c.ResponseWriter.Write(b)
}

func (c *captureWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (i *idempotency) maybePurge() {
	i.mu.Lock()
	due := time.Since(i.lastPurge) > time.Hour
	if due {
		i.lastPurge = time.Now()
	}
	i.mu.Unlock()
	if due {
		go func() {
			if _, err := i.st.PurgeIdempotency(); err != nil {
				log.Printf("清理幂等键失败: %v", err)
			}
		}()
	}
}

func (i *idempotency) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(idempotencyHeader)
		if key == "" || !isWrite(r.Method) || i.st == nil {
			next.ServeHTTP(w, r)
			return
		}
		if !validIdempotencyKey(key) {
			httpx.WriteErr(w, http.StatusBadRequest, errBadIdempotencyKey)
			return
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(key))
		mu := &i.locks[h.Sum32()%uint32(len(i.locks))]
		mu.Lock()
		defer mu.Unlock()

		path := r.URL.Path
		prev, err := i.st.GetIdempotentResponse(key)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if prev != nil {
			if prev.Method != r.Method || prev.Path != path {
				httpx.WriteErr(w, http.StatusUnprocessableEntity, errIdempotencyKeyReused)
				return
			}
			if prev.ContentType != "" {
				w.Header().Set("Content-Type", prev.ContentType)
			}
			w.Header().Set(idempotencyReplayed, "true")
			w.WriteHeader(prev.Status)
			_, _ = w.Write(prev.Body)
			return
		}

		cw := &captureWriter{ResponseWriter: w}
		next.ServeHTTP(cw, r)
		if cw.status >= 200 && cw.status < 300 && !cw.overflow {
			if err := i.st.SaveIdempotentResponse(store.IdempotentResponse{
				Key: key, Method: r.Method, Path: path, Status: cw.status,
				ContentType: cw.Header().Get("Content-Type"), Body: cw.buf.Bytes(),
			}); err != nil {
				log.Printf("记录幂等键失败: %v", err)
			}
		}
		i.maybePurge()
	})
}

type idemError string

func (e idemError) Error() string { return string(e) }

const (
	errBadIdempotencyKey    = idemError("Idempotency-Key 需为 8–128 个可见 ASCII 字符")
	errIdempotencyKeyReused = idemError("该 Idempotency-Key 已用于另一个请求")
)
