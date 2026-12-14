package provider

import (
	"context"
	"errors"
	"io"
	"log"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"

	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

type faultStore struct {
	recordingStore
	failure error
}

func (s *faultStore) SaveProvider(ctx context.Context, snap providerstore.Snapshot) error {
	if s.failure != nil {
		return s.failure
	}
	return s.recordingStore.SaveProvider(ctx, snap)
}
func (s *faultStore) DeleteProvider(ctx context.Context, name string) error {
	if s.failure != nil {
		return s.failure
	}
	return s.recordingStore.DeleteProvider(ctx, name)
}

func TestProviderWriteFailuresAreNotPublished(t *testing.T) {
	offline := errors.New("store offline")
	store := &faultStore{failure: offline}
	m := NewManager(t.Context(), nil, nil, nil, nil, log.New(io.Discard, "", 0), WithPersistence(store))
	spec := config.ProviderSpec{Name: "paper", Adapter: "stub", Config: map[string]any{"config": map[string]any{"depth": 1}}}
	if _, err := m.Create(t.Context(), spec, false); !errors.Is(err, offline) {
		t.Fatalf("missing create error: %v", err)
	}
	if m.HasProvider("paper") {
		t.Fatal("unpersisted provider visible")
	}
	store.failure = nil
	if _, err := m.Create(t.Context(), spec, false); err != nil {
		t.Fatal(err)
	}
	store.failure = offline
	spec.Config["config"].(map[string]any)["depth"] = 2
	if _, err := m.Update(t.Context(), spec, false); !errors.Is(err, offline) {
		t.Fatalf("missing update error: %v", err)
	}
	if err := m.Remove("paper"); !errors.Is(err, offline) {
		t.Fatalf("missing delete error: %v", err)
	}
	got, ok := m.ProviderMetadataFor("paper")
	if !ok || got.Settings["depth"] != 1 {
		t.Fatalf("failed writes leaked: %+v", got)
	}
}

func TestStartingProviderCannotBeRemovedAndReused(t *testing.T) {
	reg := NewRegistry()
	started := make(chan struct{})
	reg.Register("pending", func(ctx context.Context, _ *pool.PoolManager, _ map[string]any) (Instance, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := NewManager(ctx, reg, nil, nil, nil, log.New(io.Discard, "", 0))
	if _, err := m.Create(ctx, config.ProviderSpec{Name: "paper", Adapter: "pending"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartProviderAsync("paper", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("start not called")
	}
	if err := m.Remove("paper"); !errors.Is(err, ErrProviderStarting) {
		t.Errorf("delete while starting: %v", err)
	}
	cancel()
	m.Wait()
}

func TestOperatorEditPreservesOnlySameAdapterCredentials(t *testing.T) {
	store := &recordingStore{}
	m := NewManager(t.Context(), nil, nil, nil, nil, log.New(io.Discard, "", 0), WithPersistence(store))
	spec := config.ProviderSpec{Name: "paper", Adapter: "first", Config: map[string]any{"config": map[string]any{"depth": 1, "api_key": "test-key", "api_secret": "test-secret"}}}
	if _, err := m.Create(t.Context(), spec, false); err != nil {
		t.Fatal(err)
	}
	spec.Config = map[string]any{"config": map[string]any{"api_key": "replacement"}}
	out, err := m.UpdateSettings(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Settings) > 0 {
		t.Fatal("redacted keys exposed or obsolete setting retained")
	}
	raw := store.saved[len(store.saved)-1].Config["config"].(map[string]any)
	if len(raw) != 2 || raw["api_key"] != "replacement" || raw["api_secret"] != "test-secret" {
		t.Fatal("partial edit lost a hidden key")
	}
	spec.Adapter = "second"
	spec.Config = map[string]any{"config": map[string]any{"depth": 10}}
	if _, err := m.UpdateSettings(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if schema.ContainsSecrets(store.saved[len(store.saved)-1].Config) {
		t.Fatal("credentials crossed adapter boundary")
	}
}
