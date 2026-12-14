package runtime

import (
	"errors"
	"fmt"

	"github.com/coachpo/meltica/internal/app/lambda/strategies"
)

// ErrTagAssigned marks a failed optional refresh after the alias is durable.
var ErrTagAssigned = errors.New("tag was assigned before the refresh failed")

// RefreshIssue identifies a failed step, not a claim that the old instance
// is still running. In particular, replacing a running instance can fail
// after it stops. Never put raw setting values or driver errors on the wire.
type RefreshIssue struct {
	Instance     string `json:"instance"`
	Selector     string `json:"selector"`
	PreviousHash string `json:"previousHash"`
	Stage        string `json:"stage"`
	Setting      string `json:"setting,omitempty"`
}

// IncompleteRefreshError is only returned after catalog publication.
// Results contains confirmed outcomes, not proposed pin changes.
type IncompleteRefreshError struct {
	Results []RefreshResult
	Issues  []RefreshIssue
	causes  []error
}

func (e *IncompleteRefreshError) Error() string { return errors.Join(e.causes...).Error() }

// Unwrap keeps underlying configuration and storage errors available to local callers.
func (e *IncompleteRefreshError) Unwrap() []error { return e.causes }

func (e *IncompleteRefreshError) record(item InstanceSummary, stage string, err error) {
	var issue RefreshIssue
	issue.Instance, issue.Selector, issue.PreviousHash, issue.Stage = item.ID, item.StrategySelector, item.StrategyHash, stage
	var setting *strategies.SettingError
	if errors.As(err, &setting) {
		issue.Setting = setting.Field
	}
	e.Issues = append(e.Issues, issue)
	e.causes = append(e.causes, fmt.Errorf("refresh %s: %w", item.ID, err))
}
