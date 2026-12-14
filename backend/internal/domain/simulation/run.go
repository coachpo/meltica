package simulation

import (
	"context"
	"errors"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Request is a single-market scenario. The gateway resolves Selector once
// and records the actual hash independently of the submitted name or tag.
type Request struct {
	Contract   schema.ScriptContract `json:"contract,omitempty"`
	Window     market.Window         `json:"window"`
	Selector   string                `json:"selector"`
	Config     map[string]any        `json:"config"`
	Parameters Parameters            `json:"parameters"`
	Seed       int32                 `json:"seed"`
}

// Header contains the economic result and run state, without the full trace.
type Header struct {
	FeedState    string `json:"feedState,omitempty"` // Public channel phase, active paper sessions only.
	ID           string `json:"id"`
	Mode         string `json:"mode"`
	Key          string `json:"key"`
	Feed         string `json:"feed"`
	Strategy     string `json:"strategy"`
	Hash         string `json:"hash"`
	Tag          string `json:"tag"`
	State        string `json:"state"`
	Started      int64  `json:"started"`
	Finished     int64  `json:"finished,omitempty"`
	First        int64  `json:"first,omitempty"`
	Last         int64  `json:"last,omitempty"`
	Observations int    `json:"observations"`
	Orders       int    `json:"orders"`
	Fills        int    `json:"fills"`
	Currency     string `json:"currency"`
	Equity       string `json:"equity"`
	PNL          string `json:"pnl"`
	Drawdown     string `json:"maxDrawdownPct"`
}

// Report pins both the selected strategy and the effective scenario.
// The input fingerprint covers sampled market data, not just timestamps.
type Report struct {
	Header       Header            `json:"header"`
	ModelVersion string            `json:"modelVersion"`
	InputHash    string            `json:"inputHash"`
	Instrument   market.Instrument `json:"instrument"`
	Request      Request           `json:"request"`
	Result       Result            `json:"result"`
	Gaps         []market.Span     `json:"gaps"`
	References   []market.Point    `json:"references"`
	Logs         []string          `json:"logs"`
	LogCount     int               `json:"logCount"`
	Message      string            `json:"message,omitempty"`
}

// ErrNotFound is returned only for an unknown simulation ID.
var ErrNotFound = errors.New("simulation not found")

// ErrSaveUnverified indicates that the report insert might have committed.
var ErrSaveUnverified = errors.New("simulation save unconfirmed; check this run ID before repeating")

// Search applies to all live and saved summaries before pagination.
type Search struct {
	Text, Mode, State, Sort string
	Descending              bool
	Offset, Limit           int32
}

// Index is a page of runs. Both counts cover the full matching selection.
type Index struct {
	Runs   []Header `json:"runs"`
	Total  int64    `json:"total"`
	Active int64    `json:"active"`
}

// Repository never touches provider, balance or order tables.
type Repository interface {
	Save(context.Context, Report) error
	Load(context.Context, string) (Report, error)
	// Gzip returns the immutable JSON wire document without copying the
	// full order ledger and chart through another decode/encode cycle.
	Gzip(context.Context, string) ([]byte, error)
	List(context.Context, Search, []Header) (Index, error)
}
