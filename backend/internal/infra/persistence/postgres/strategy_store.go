package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	json "github.com/goccy/go-json"
)

// Save upserts the provided strategy snapshot.
func (s *ContextStore) Save(ctx context.Context, snapshot strategystore.Snapshot) error {
	return s.write(ctx, func(q *sqlc.Queries) error { return saveStrategy(ctx, q, snapshot) })
}

func saveStrategy(ctx context.Context, q *sqlc.Queries, snapshot strategystore.Snapshot) error {
	id := strings.TrimSpace(snapshot.ID)
	if id == "" {
		return fmt.Errorf("strategy store: instance id required")
	}

	payload, err := encodeStrategyMetadata(snapshot)
	if err != nil {
		return err
	}
	status := "stopped"
	if snapshot.Running {
		status = "running"
	}
	configHash := computeStrategyConfigHash(snapshot)

	metadataBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("strategy store: encode metadata: %w", err)
	}

	origin, err := parseUUID(snapshot.OriginID)
	if err != nil {
		return fmt.Errorf("strategy origin: %w", err)
	}
	params := sqlc.UpsertStrategyInstanceParams{
		OriginID:           origin,
		InstanceID:         id,
		StrategyIdentifier: strings.TrimSpace(snapshot.Strategy.Identifier),
		Tag:                strings.TrimSpace(snapshot.Strategy.Tag),
		Status:             status,
		ConfigHash:         configHash,
		Description:        "",
		Metadata:           metadataBytes,
	}
	if _, err := q.UpsertStrategyInstance(ctx, params); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("strategy origin does not match stored identity")
		}
		return fmt.Errorf("strategy store: upsert snapshot: %w", err)
	}
	return nil
}

// Delete retires a strategy but keeps its immutable order origin.
func (s *ContextStore) Delete(ctx context.Context, id string) error {
	return s.write(ctx, func(q *sqlc.Queries) error { return retireStrategy(ctx, q, id) })
}

func retireStrategy(ctx context.Context, q *sqlc.Queries, id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("strategy store: instance id required")
	}
	if err := q.RetireStrategyInstance(ctx, trimmed); err != nil {
		return fmt.Errorf("strategy store: retire instance: %w", err)
	}
	return nil
}

// Load retrieves active definitions only; retired owners never resume.
func (s *ContextStore) Load(ctx context.Context) ([]strategystore.Snapshot, error) {
	q, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListStrategyInstances(ctx)
	if err != nil {
		return nil, fmt.Errorf("strategy store: select snapshots: %w", err)
	}
	var snapshots []strategystore.Snapshot
	for _, row := range rows {
		decoded, err := decodeStrategyMetadata(row.Metadata)
		if err != nil {
			return nil, err
		}
		snapshot := strategystore.Snapshot{
			OriginID:        row.ID.String(),
			ID:              row.InstanceID,
			Strategy:        decoded.Strategy,
			Providers:       decoded.Providers,
			ProviderSymbols: decoded.ProviderSymbols,
			Running:         strings.EqualFold(strings.TrimSpace(row.Status), "running"),
			Dynamic:         decoded.Dynamic,
			Baseline:        decoded.Baseline,
			Metadata:        decoded.Metadata,
			UpdatedAt:       row.UpdatedAt.Time,
		}
		if snapshot.Strategy.Identifier == "" {
			snapshot.Strategy.Identifier = row.StrategyIdentifier
		}
		if snapshot.Strategy.Tag == "" {
			snapshot.Strategy.Tag = row.Tag
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

type strategyMetadata struct {
	Strategy        strategystore.Strategy `json:"strategy"`
	Providers       []string               `json:"providers"`
	ProviderSymbols map[string][]string    `json:"providerSymbols"`
	Dynamic         bool                   `json:"dynamic"`
	Baseline        bool                   `json:"baseline"`
	Metadata        map[string]any         `json:"metadata"`
}

func encodeStrategyMetadata(snapshot strategystore.Snapshot) (strategyMetadata, error) {
	meta := strategyMetadata{
		Strategy: strategystore.Strategy{
			Identifier: strings.TrimSpace(snapshot.Strategy.Identifier),
			Selector:   strings.TrimSpace(snapshot.Strategy.Selector),
			Tag:        strings.TrimSpace(snapshot.Strategy.Tag),
			Hash:       strings.TrimSpace(snapshot.Strategy.Hash),
			Contract:   snapshot.Strategy.Contract,
			Config:     cloneMap(snapshot.Strategy.Config),
		},
		Providers:       cloneStringSlice(snapshot.Providers),
		ProviderSymbols: cloneProviderSymbols(snapshot.ProviderSymbols),
		Dynamic:         snapshot.Dynamic,
		Baseline:        snapshot.Baseline,
		Metadata:        cloneMap(snapshot.Metadata),
	}
	return meta, nil
}

func decodeStrategyMetadata(raw []byte) (strategyMetadata, error) {
	if len(raw) == 0 {
		return strategyMetadata{
			Strategy: strategystore.Strategy{
				Identifier: "",
				Selector:   "",
				Tag:        "",
				Hash:       "",
				Contract:   0,
				Config:     make(map[string]any),
			},
			Providers:       []string{},
			ProviderSymbols: map[string][]string{},
			Dynamic:         false,
			Baseline:        false,
			Metadata:        make(map[string]any),
		}, nil
	}
	var meta strategyMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return strategyMetadata{}, fmt.Errorf("strategy store: decode metadata: %w", err)
	}
	if meta.Strategy.Config == nil {
		meta.Strategy.Config = make(map[string]any)
	}
	if meta.ProviderSymbols == nil {
		meta.ProviderSymbols = make(map[string][]string)
	}
	if meta.Metadata == nil {
		meta.Metadata = make(map[string]any)
	}
	return meta, nil
}

func computeStrategyConfigHash(snapshot strategystore.Snapshot) string {
	payload := struct {
		Identifier string              `json:"identifier"`
		Selector   string              `json:"selector"`
		Providers  []string            `json:"providers"`
		Symbols    map[string][]string `json:"symbols"`
		Config     map[string]any      `json:"config"`
	}{
		Identifier: strings.TrimSpace(snapshot.Strategy.Identifier),
		Selector:   strings.TrimSpace(snapshot.Strategy.Selector),
		Providers:  cloneStringSlice(snapshot.Providers),
		Symbols:    cloneProviderSymbols(snapshot.ProviderSymbols),
		Config:     cloneMap(snapshot.Strategy.Config),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneProviderSymbols(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for key, symbols := range in {
		out[key] = cloneStringSlice(symbols)
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
