package archive

import (
	"fmt"
	"slices"
	"testing"

	"github.com/coachpo/meltica/internal/domain/market"
)

func historyPoints(ids ...int64) []market.Point {
	points := make([]market.Point, len(ids))
	for i, id := range ids {
		points[i] = market.Point{Time: 1000 + id/4, Sequence: id, Received: 5000, Price: "46804.79", Quantity: "0.001", Side: "buy", Origin: "fixture"}
	}
	return points
}

func TestPageSummaryKeepsPriorSnapshotsAndTimestampTies(t *testing.T) {
	var current Report
	current.observe(historyPoints(6, 7, 5), 2)
	before := current
	current.observe(historyPoints(11, 10, 9, 8), 4)
	current.observe(historyPoints(1, 2, 3), 0)
	current.observe(nil, 0)
	if current.Pages != 4 || current.Written != 6 || current.Received != 10 || current.Latest.Sequence != 11 || current.Latest.Time != 1002 {
		t.Fatal(current)
	}
	if before.Latest.Sequence != 7 || before.Latest.Time != 1001 || before.Received != 3 || before.Written != 2 || before.Pages != 1 {
		t.Fatal("prior progress snapshot changed", before)
	}
}

func TestSequenceBreaksAreIndependentOfPageDirection(t *testing.T) {
	for _, tc := range []struct {
		kind                    string
		first, second, expected []int64
	}{
		{"oldest-first", []int64{0, 1, 3}, []int64{7, 8, 11, 11}, []int64{1, 3, 3, 7, 8, 11}},
		{"newest-first", []int64{11, 11, 8, 7}, []int64{3, 1, 0}, []int64{8, 11, 3, 7, 1, 3}},
		{"unordered", []int64{1, 3, 0}, []int64{8, 7, 11, 11}, []int64{1, 3, 3, 7, 8, 11}},
		{"one row", []int64{1}, []int64{4}, []int64{1, 4}},
		{"same ms", []int64{6, 4}, []int64{8, 7}, []int64{4, 6}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var edges pageEdges
			var got []int64
			for _, ids := range [][]int64{tc.first, nil, tc.second} {
				points := historyPoints(ids...)
				copyBefore := slices.Clone(points)
				for _, jump := range edges.observe(points) {
					got = append(got, jump.First.Sequence, jump.Last.Sequence)
				}
				if !slices.Equal(points, copyBefore) {
					t.Fatal("input page mutated")
				}
			}
			if !slices.Equal(got, tc.expected) {
				t.Fatal(got, tc.expected)
			}
		})
	}
}

// BenchmarkHistoryProgress isolates summarization and sequence checks from
// network and database costs at actual public page sizes.
func BenchmarkHistoryProgress(b *testing.B) {
	for _, tc := range []struct {
		n          int
		descending bool
	}{{1, false}, {100, true}, {1000, false}} {
		b.Run(fmt.Sprintf("%d/reverse=%t", tc.n, tc.descending), func(b *testing.B) {
			ids := make([]int64, tc.n)
			for i := range ids {
				ids[i] = int64(i + 1)
			}
			if tc.descending {
				slices.Reverse(ids)
			}
			points := historyPoints(ids...)
			b.ReportAllocs()
			for b.Loop() {
				var r Report
				var edges pageEdges
				r.observe(points, int64(len(points)))
				if len(edges.observe(points)) != 0 || r.Latest.Sequence != int64(tc.n) || r.Received != int64(tc.n) {
					b.Fatal("wrong summary")
				}
			}
		})
	}
}
