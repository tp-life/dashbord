// Package contract is market's (行情) public capability contract: IDs and request/response shapes
// only.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the provider module's ID.
const ModuleID = "market"

// EventAlert is published when a price alert fires (consumed by push & UI live notifications).
const EventAlert = "market.alert"

// NoteSnapshotV1 returns a live quote and trend series for a market reference (published notes
// embed it as a card).
var NoteSnapshotV1 = broker.Cap[SnapshotReq, Snapshot]("market.note_snapshot.v1")

// SnapshotReq names an instrument ("cn:600519", "crypto:BTC-USDT", …) and an optional period
// (intraday, 1m … 1w).
type SnapshotReq struct {
	Ref    string `json:"ref"`
	Period string `json:"period,omitempty"`
}

// Snapshot is the quote and series; prices are display strings.
type Snapshot struct {
	Ref       string    `json:"ref"`
	Name      string    `json:"name"`
	Code      string    `json:"code"`
	Exchange  string    `json:"exchange"`
	Period    string    `json:"period"`
	Price     string    `json:"price"`
	Change    string    `json:"change"`
	ChangePct float64   `json:"change_pct"`
	Time      string    `json:"time"`
	Series    []float64 `json:"series,omitempty"`
	Base      float64   `json:"base"`
	UpGreen   bool      `json:"up_green"`
}
