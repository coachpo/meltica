# Event delivery and ownership

> **读取时机**：修改事件归属、投递、回放、池或订阅行为前。
> **适用路径**：`backend/internal/infra/bus/eventbus/**`、`backend/internal/infra/pool/**`、`backend/internal/infra/adapters/shared/publisher.go`、`backend/internal/app/dispatcher/runtime.go`、`backend/internal/app/lambda/core/base.go`、`backend/internal/domain/schema/clone.go`

The producer owns a pooled event until handoff. The dispatcher returns duplicates. Once `Publish` is called, the bus owns the original on success and failure, even with no subscribers. Do not return that object again from the publisher. See the [publisher](../internal/infra/adapters/shared/publisher.go) and [bus contract](../internal/infra/bus/eventbus/memory.go).

Fan-out gives each subscriber an independent copy. The bus reclaims failed or dropped copies; after successful handoff the consumer is responsible. The [lambda](../internal/app/lambda/core/base.go) recycles the event after handling, including filtered events, and drains queued events on cancellation. Do not retain the pooled object past the callback.

The [durable bus](../internal/infra/bus/eventbus/durable.go) provides at-least-once handoff to the inner bus. A failed delivery mark can lead to replay; a slow subscriber can still lose the oldest buffered event. Neither an outbox row nor a successful publish proves that every strategy processed an event exactly once.

Use the [event gap checks](operations.md#event-gaps) to distinguish exhausted pools, duplicate suppression and backpressure.
