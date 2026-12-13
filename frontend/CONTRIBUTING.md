# Operator UI contributions

Use `frontend/` as the working directory. Follow the [shared contribution rules](../CONTRIBUTING.md) and [UI boundaries](ARCHITECTURE.md).

## Contract changes

Edit [the OpenAPI source](frontend-api.yaml) and run `pnpm generate:api-types`, never hand-edit [its output](src/lib/api-types.ts). Check the affected [response schemas](src/lib/api/schemas.ts) and [MSW handlers](src/mocks/handlers.ts), including failure statuses and payloads. Add coverage for new API helpers.

Keep [query keys](src/lib/hooks/query-keys.ts) stable for equivalent filters. Mutations need feedback for user-visible outcomes and must invalidate related data: instance changes can affect providers and revision usage; provider changes can affect balances and dependent instances. Check cache and error behavior, not just the successful response.

## Components

Reuse [shared primitives](src/components/ui), semantic tokens and variants. Compose behavior at the call site rather than adding compatibility props. Preserve keyboard access, overlay titles and the scroll behavior used by virtualized pickers and tables.

## Pull requests

Branch from `main`. For UI changes, include screenshots and state whether API types or MSW handlers changed.

## Verification

Run `pnpm lint && pnpm test` for frontend code changes and before opening a PR. Vitest excludes `tests/`: put unit and hook tests next to their code or in `__tests__/`. Its [MSW setup](vitest.setup.ts) does not isolate Playwright. For end-to-end scenarios, keep `TC_###_description.test.ts` filenames and repeat the ID and operator behavior in the test title. For affected browser flows, follow [UI acceptance](docs/ui-e2e.md) before opening the PR.
