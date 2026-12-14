package risk

import "github.com/coachpo/meltica/internal/domain/schema"

// OpenCount counts reservations rather than callback completions. A market
// maker can restart or miss a callback without forgetting a working order.
func (m *Manager) OpenCount(instance string, key schema.MarketKey, side schema.TradeSide) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, order := range m.orders {
		if order.instance == instance && order.provider == key.Provider && order.symbol == key.Symbol && order.side == side {
			n++
		}
	}
	return n
}

// Reservations returns the number of unconfirmed and working orders per
// instance, independent of whether the strategy is currently running.
func (m *Manager) Reservations() map[string]int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make(map[string]int)
	for _, order := range m.orders {
		result[order.instance]++
	}
	return result
}
