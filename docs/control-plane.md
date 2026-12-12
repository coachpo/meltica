# Control-plane contract

> **读取时机**：变更控制面路由、调用方或策略选择与刷新语义前。
> **适用路径**：`frontend/frontend-api.yaml`、`frontend/src/lib/api/**`、`backend/internal/infra/server/http/**`、`backend/internal/app/lambda/runtime/strategy_modules.go`、`frontend/src/app/strategies/modules/page.tsx`

Use the [wire contract](../frontend/frontend-api.yaml) and [shared terms](glossary.md). A successful write and a change to running state are separate outcomes.

## Providers and instances

A provider start is asynchronous. Wait for a running provider before starting a dependent instance. An instance’s strategy identifier, providers and symbol assignments are immutable; updates can restart a running instance. A provider with dependent instances cannot be removed.

## Revision management

Upload or update the complete source as specified by the [metadata decision](adr/0001-source-owned-metadata.md). The module determines the write target even on update. A successful upload promotes `latest` on disk and still requires a refresh. Compilation and metadata diagnostics belong to the validation response, not the generic error message.

The module list is a loaded catalog, not a list of consumers. Query revision usage separately, including stopped instances when checking pins. The registry export pairs the on-disk manifest with live usage; do not install the whole export as a manifest.

Moving an alias leaves the previous revision on disk. A tag change can refresh the strategy immediately unless refresh is explicitly disabled. Removing an alias does not remove its revision. Reassign `latest` rather than deleting it; removing the last alias of a revision requires an explicit orphan override.

A targeted refresh reloads the catalog but limits which instance selectors or pins are reconsidered. Empty target lists request a full refresh. A retired result may mean no matching instance, and a successful response does not attest that every restart succeeded. Check instance state after [activation](operations.md#strategy-activation-and-retirement).
