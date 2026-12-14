package shared

import (
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestBookReplaysPendingDiffsAndKeepsWirePrecision(t *testing.T) {
	book := NewOrderBookAssembler(2)
	for _, change := range []OrderBookDiff{
		{SequenceID: 13, Bids: []schema.PriceLevel{{Price: "101.00", Quantity: "1.0000"}}},
		{SequenceID: 10, Bids: []schema.PriceLevel{{Price: "111", Quantity: "1"}}},
		{SequenceID: 11, Bids: []schema.PriceLevel{{Price: "101", Quantity: "3"}}},
	} {
		if _, ok, err := book.ApplyDiff(change); ok || err != nil {
			t.Fatalf("before snapshot: %t %v", ok, err)
		}
	}
	snapshot, err := book.ApplySnapshot(10, schema.BookSnapshotPayload{
		Bids: []schema.PriceLevel{{Price: "100.0", Quantity: "1.020"}, {Price: "99", Quantity: "2"}},
		Asks: []schema.PriceLevel{{Price: "103", Quantity: "1"}, {Price: "102", Quantity: "2"}},
	})
	if err != nil || !book.HasSnapshot() {
		t.Fatalf("snapshot: %v", err)
	}
	if snapshot.FinalUpdateID != 13 || len(snapshot.Bids) != 2 || snapshot.Bids[0].Price != "101.00" || snapshot.Bids[0].Quantity != "1.0000" || snapshot.Bids[1].Quantity != "1.020" || snapshot.Asks[0].Price != "102" {
		t.Fatalf("wrong replay, sorting or precision: %+v", snapshot)
	}
	if _, applied, err := book.ApplyDiff(OrderBookDiff{SequenceID: 12}); applied || err != nil {
		t.Fatalf("accepted stale diff: %t %v", applied, err)
	}
	next, applied, err := book.ApplyDiff(OrderBookDiff{SequenceID: 14, Bids: []schema.PriceLevel{{Price: "101.0", Quantity: "0.0"}}})
	if err != nil || !applied || len(next.Bids) != 2 || next.Bids[1].Price != "99" {
		t.Fatalf("reveal deeper level: %+v %v", next, err)
	}
}

func TestBookBadLevelDoesNotPartiallyMutateEitherSide(t *testing.T) {
	book := NewOrderBookAssembler(0)
	initial := schema.BookSnapshotPayload{Bids: []schema.PriceLevel{{Price: "1", Quantity: "5"}}, Asks: []schema.PriceLevel{{Price: "2", Quantity: "4"}}}
	if _, err := book.ApplySnapshot(1, initial); err != nil {
		t.Fatal(err)
	}
	if _, _, err := book.ApplyDiff(OrderBookDiff{SequenceID: 2, Bids: []schema.PriceLevel{{Price: "1", Quantity: "0"}}, Asks: []schema.PriceLevel{{Price: "2", Quantity: "invalid"}}}); err == nil {
		t.Fatal("bad diff accepted")
	}
	after, ok, err := book.ApplyDiff(OrderBookDiff{SequenceID: 2, Timestamp: time.Unix(42, 0)})
	if err != nil || !ok || len(after.Bids) != 1 || after.Bids[0].Quantity != "5" || after.Asks[0].Quantity != "4" || !after.LastUpdate.Equal(time.Unix(42, 0)) {
		t.Fatalf("bad diff mutated book: %+v %v", after, err)
	}
	if _, err := book.ApplySnapshot(3, schema.BookSnapshotPayload{Bids: []schema.PriceLevel{{Price: "oops", Quantity: "7"}}}); err == nil {
		t.Fatal("invalid price in replacement accepted")
	}
	next, ok, err := book.ApplyDiff(OrderBookDiff{SequenceID: 3})
	if err != nil || !ok || len(next.Bids) != 1 || next.Bids[0].Quantity != "5" {
		t.Fatalf("invalid replacement damaged book: %+v %v", next, err)
	}
}

func TestLinkedDepthStreamAcceptsResetButNotGap(t *testing.T) {
	book := NewOrderBookAssembler(0)
	if _, err := book.ApplySnapshot(20, schema.BookSnapshotPayload{}); err != nil {
		t.Fatal(err)
	}
	prev := uint64(20)
	result, ok, err := book.ApplyDiff(OrderBookDiff{PreviousID: &prev, SequenceID: 0, Asks: []schema.PriceLevel{{Price: "10", Quantity: "1"}}})
	if err != nil || !ok || result.FinalUpdateID != 0 {
		t.Fatalf("valid reset: %+v, %v", result, err)
	}
	if _, ok, err := book.ApplyDiff(OrderBookDiff{PreviousID: &prev, SequenceID: 22}); ok || err == nil {
		t.Fatal("gap not rejected")
	}
	prev = 0
	if _, ok, err := book.ApplyDiff(OrderBookDiff{PreviousID: &prev, SequenceID: 0}); ok || err != nil {
		t.Fatalf("heartbeat: %v, %v", ok, err)
	}
}
