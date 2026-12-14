package spending

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/coachpo/meltica/internal/domain/funds"
)

func TestAccountLocksCancelWaitingAttemptsIndependently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accounts := New(nil, nil, nil)
		ctx, cancel := context.WithCancel(t.Context())
		first, err := accounts.Acquire(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		blocked := make(chan error, 1)
		go func() {
			release, err := accounts.Acquire(ctx, "one")
			if err == nil {
				release()
			}
			blocked <- err
		}()
		synctest.Wait()
		if len(blocked) != 0 {
			t.Fatal("same UID entered the lane twice")
		}
		other, err := accounts.Acquire(t.Context(), "two")
		if err != nil {
			t.Fatal(err)
		}
		other()
		cancel()
		if <-blocked == nil {
			t.Fatal("canceled wait admitted")
		}
		first()
		if len(accounts.lanes) != 0 {
			t.Fatal("lane leak")
		}
		again, err := accounts.Acquire(t.Context(), "one")
		if err != nil {
			t.Fatal(err)
		}
		again()
	})
}

type debitReader struct {
	funds.Store
	reads int
}

func (d *debitReader) UnsettledDebit(_ context.Context, _, _, _, _ string, ids []string) (bool, error) {
	d.reads++
	return len(ids) > 0, nil
}
func TestPendingChangeDuringBindingRequiresANewCheck(t *testing.T) {
	d := new(debitReader)
	var pending []string
	accounts := New(d, func() []string { return pending }, func(ctx context.Context) error { return ctx.Err() })
	if accounts.Authorize(t.Context(), funds.Record{}, func() bool { pending = []string{"changed"}; return true }) || d.reads != 2 {
		t.Fatal("stale authorization", d.reads)
	}
}

func TestTransferApprovalMustRemainCurrentWhileWriterIsChecked(t *testing.T) {
	current := true
	a := New(new(debitReader), func() []string { return nil }, func(context.Context) error { current = false; return nil })
	if a.Authorize(t.Context(), funds.Record{}, func() bool { return current }) {
		t.Fatal("verified old binding before ownership check")
	}
}
