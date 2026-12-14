package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
)

// SaveProvider upserts a provider snapshot.
func (s *ContextStore) SaveProvider(ctx context.Context, snapshot providerstore.Snapshot) error {
	return s.write(ctx, func(q *sqlc.Queries) error { return saveProvider(ctx, q, snapshot) })
}

func saveProvider(ctx context.Context, q *sqlc.Queries, snapshot providerstore.Snapshot) error {
	name := strings.TrimSpace(snapshot.Name)
	if name == "" {
		return fmt.Errorf("provider store: provider name required")
	}

	display := strings.TrimSpace(snapshot.DisplayName)
	if display == "" {
		display = name
	}

	connection, err := encodeJSON(snapshot.Config)
	if err != nil {
		return fmt.Errorf("marshal provider config: %w", err)
	}
	metadata, err := encodeJSON(snapshot.Metadata)
	if err != nil {
		return fmt.Errorf("marshal provider metadata: %w", err)
	}

	params := sqlc.UpsertProviderParams{
		Alias:             name,
		DisplayName:       display,
		AdapterIdentifier: strings.TrimSpace(snapshot.Adapter),
		Connection:        connection,
		Status:            strings.TrimSpace(snapshot.Status),
		Metadata:          metadata,
	}
	if _, err := q.UpsertProvider(ctx, params); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: cannot change adapter for %s", providerstore.ErrProviderInUse, name)
		}
		return fmt.Errorf("upsert provider: %w", err)
	}
	return nil
}

// DeleteProvider removes a provider snapshot.
func (s *ContextStore) DeleteProvider(ctx context.Context, name string) error {
	return s.write(ctx, func(q *sqlc.Queries) error { return deleteProvider(ctx, q, name) })
}

func deleteProvider(ctx context.Context, q *sqlc.Queries, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("provider store: provider name required")
	}
	if err := q.DeleteProviderByAlias(ctx, trimmed); err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.Code == "23503" {
			return fmt.Errorf("%w: %s", providerstore.ErrProviderInUse, trimmed)
		}
		return fmt.Errorf("delete provider: %w", err)
	}
	return nil
}

// LoadProviders retrieves all provider snapshots.
func (s *ContextStore) LoadProviders(ctx context.Context) ([]providerstore.Snapshot, error) {
	q, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	var snapshots []providerstore.Snapshot
	for _, row := range rows {
		configMap, err := decodeJSON(row.Connection)
		if err != nil {
			return nil, fmt.Errorf("decode provider config: %w", err)
		}
		metadataMap, err := decodeJSON(row.Metadata)
		if err != nil {
			return nil, fmt.Errorf("decode provider metadata: %w", err)
		}
		snapshots = append(snapshots, providerstore.Snapshot{
			Name:        row.Alias,
			DisplayName: row.DisplayName,
			Adapter:     row.AdapterIdentifier,
			Config:      configMap,
			Status:      row.Status,
			Metadata:    metadataMap,
		})
	}
	return snapshots, nil
}

// SaveRoutes replaces all persisted routes for a provider.
func (s *ContextStore) SaveRoutes(ctx context.Context, provider string, routes []providerstore.RouteSnapshot) error {
	return s.write(ctx, func(q *sqlc.Queries) error { return saveRoutes(ctx, q, provider, routes) })
}

func saveRoutes(ctx context.Context, q *sqlc.Queries, provider string, routes []providerstore.RouteSnapshot) error {
	trimmed := strings.TrimSpace(provider)
	if trimmed == "" {
		return fmt.Errorf("provider store: provider name required")
	}
	providerID, err := lookupProviderID(ctx, q, trimmed)
	if err != nil {
		return err
	}
	if err := q.DeleteRoutesByProvider(ctx, providerID); err != nil {
		return fmt.Errorf("clear routes: %w", err)
	}
	for idx, route := range routes {
		payload, err := json.Marshal(route)
		if err != nil {
			return fmt.Errorf("marshal route: %w", err)
		}
		symbol := strings.ToUpper(string(route.Type))
		if symbol == "" {
			symbol = fmt.Sprintf("ROUTE-%d", idx)
		}
		params := sqlc.UpsertProviderRouteParams{
			ProviderID: providerID,
			Symbol:     symbol,
			Route:      payload,
			Version:    1,
			Metadata:   []byte("{}"),
		}
		if _, err := q.UpsertProviderRoute(ctx, params); err != nil {
			return fmt.Errorf("upsert route: %w", err)
		}
	}

	return nil
}

// LoadRoutes retrieves persisted routes for a provider.
func (s *ContextStore) LoadRoutes(ctx context.Context, provider string) ([]providerstore.RouteSnapshot, error) {
	q, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(provider)
	if trimmed == "" {
		return nil, fmt.Errorf("provider store: provider name required")
	}
	providerID, err := lookupProviderID(ctx, q, trimmed)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListProviderRoutes(ctx, providerID)
	if err != nil {
		return nil, fmt.Errorf("select routes: %w", err)
	}
	var routes []providerstore.RouteSnapshot
	for _, row := range rows {
		var snapshot providerstore.RouteSnapshot
		if err := json.Unmarshal(row.Route, &snapshot); err != nil {
			return nil, fmt.Errorf("unmarshal route: %w", err)
		}
		routes = append(routes, snapshot)
	}
	return routes, nil
}

// DeleteRoutes removes persisted routes for a provider.
func (s *ContextStore) DeleteRoutes(ctx context.Context, provider string) error {
	return s.SaveRoutes(ctx, provider, nil)
}

func lookupProviderID(ctx context.Context, q *sqlc.Queries, name string) (int64, error) {
	id, err := q.GetProviderID(ctx, strings.TrimSpace(name))
	if err != nil {
		return 0, fmt.Errorf("lookup provider id: %w", err)
	}
	return id, nil
}

func encodeJSON(value map[string]any) ([]byte, error) {
	if len(value) == 0 {
		return []byte("{}"), nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("json marshal: %w", err)
	}
	return data, nil
}

func decodeJSON(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("json unmarshal: %w", err)
	}
	return out, nil
}
