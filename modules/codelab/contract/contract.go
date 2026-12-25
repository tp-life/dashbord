// Package contract is the codelab (源码) module's public protocol: capability IDs with their
// request and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the codelab module's ID.
const ModuleID = "codelab"

// Capabilities provided by codelab (codelab.repos.v1 still takes JSON).
var (
	// ActivityV1 lists when route steps were completed, for learning streaks.
	ActivityV1 = broker.Cap[ActivityReq, Activity]("codelab.activity.v1")
)

// ActivityReq is ActivityV1's request (no fields yet).
type ActivityReq struct{}

// Activity is ActivityV1's response: Unix timestamps (seconds) of completed route steps.
type Activity struct {
	DoneAt []int64 `json:"done_at"`
}
