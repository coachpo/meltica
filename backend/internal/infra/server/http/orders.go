package httpserver

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/google/uuid"
)

func (s *httpServer) mountOrders(root *http.ServeMux, token string) {
	journal := http.NewServeMux()
	journal.HandleFunc("GET /orders", s.orders)
	journal.HandleFunc("GET /orders/{order}/executions", s.executions)
	protected := privateAccount(journal, token, "configure gateway authentication before viewing the order journal")
	root.Handle("/orders", protected)
	root.Handle("/orders/", protected)
}

func journalPage(r *http.Request) (int, int, error) {
	q := r.URL.Query()
	count, err := bounded(q.Get("limit"), 1, 50, 200)
	if err != nil {
		return 0, 0, fmt.Errorf("limit: %w", err)
	}
	start, err := bounded(q.Get("offset"), 0, 0, 2147483647)
	if err != nil {
		return 0, 0, fmt.Errorf("offset: %w", err)
	}
	return int(start), int(count), nil
}

func validRecordID(raw string) bool { return len(raw) == 36 && uuid.Validate(raw) == nil }

// The journal addresses immutable origins, never the active instance
// currently using the same display name.
func (s *httpServer) orders(w http.ResponseWriter, r *http.Request) {
	if s.orderStore == nil {
		writeError(w, 503, "order store unavailable")
		return
	}
	offset, limit, err := journalPage(r)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	q := r.URL.Query()
	origin, id := q.Get("originId"), q.Get("orderId")
	if (origin != "" && !validRecordID(origin)) || (id != "" && !validRecordID(id)) {
		writeError(w, 400, "orderId and originId must be UUIDs")
		return
	}
	archived := q.Get("archived")
	if archived != "" && archived != "true" && archived != "false" {
		writeError(w, 400, "invalid archived filter")
		return
	}
	var states []string
	for _, state := range q["state"] {
		switch state {
		case "PENDING", "ACK", "PARTIAL", "FILLED", "REJECTED", "CANCELLED", "EXPIRED":
			states = append(states, state)
		default:
			writeError(w, 400, "invalid order state")
			return
		}
	}
	rows, err := s.orderStore.ListOrders(r.Context(), orderstore.OrderQuery{
		StrategyInstance: "", OrderID: id, OriginID: origin, ArchivedOnly: archived == "true", Search: q.Get("q"), Provider: strings.TrimSpace(q.Get("provider")), States: states, Offset: offset, Limit: limit + 1,
	})
	if err != nil {
		writeError(w, 500, "order journal unavailable")
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	writeJSON(w, 200, map[string]any{"orders": rows, "offset": offset, "more": more})
}

func (s *httpServer) executions(w http.ResponseWriter, r *http.Request) {
	if s.orderStore == nil {
		writeError(w, 503, "order store unavailable")
		return
	}
	offset, limit, err := journalPage(r)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	id := r.PathValue("order")
	if !validRecordID(id) {
		writeError(w, 400, "orderId must be a UUID")
		return
	}
	rows, err := s.orderStore.ListExecutions(r.Context(), orderstore.ExecutionQuery{
		StrategyInstance: "", Provider: "", OrderID: id, Offset: offset, Limit: limit + 1,
	})
	if err != nil {
		writeError(w, 500, "execution journal unavailable")
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	writeJSON(w, 200, map[string]any{"executions": rows, "offset": offset, "more": more})
}
