package core

import (
	"net/http"

	"dashbord/internal/store"

	wbcore "github.com/tp-life/dashbord/pkg/workbench/core"
)

type storeIdempotencyAdapter struct{ st *store.Store }

func (a storeIdempotencyAdapter) GetIdempotentResponse(key string) (*wbcore.IdempotentResponse, error) {
	r, err := a.st.GetIdempotentResponse(key)
	if err != nil || r == nil {
		return nil, err
	}
	return &wbcore.IdempotentResponse{
		Key:         r.Key,
		Method:      r.Method,
		Path:        r.Path,
		Status:      r.Status,
		ContentType: r.ContentType,
		Body:        r.Body,
	}, nil
}

func (a storeIdempotencyAdapter) SaveIdempotentResponse(r wbcore.IdempotentResponse) error {
	return a.st.SaveIdempotentResponse(store.IdempotentResponse{
		Key:         r.Key,
		Method:      r.Method,
		Path:        r.Path,
		Status:      r.Status,
		ContentType: r.ContentType,
		Body:        r.Body,
	})
}

func (a storeIdempotencyAdapter) PurgeIdempotency() (int64, error) {
	return a.st.PurgeIdempotency()
}

func newIdempotencyMiddleware(st *store.Store) func(http.Handler) http.Handler {
	if st == nil {
		return wbcore.NewIdempotencyMiddleware(nil)
	}
	return wbcore.NewIdempotencyMiddleware(storeIdempotencyAdapter{st: st})
}
