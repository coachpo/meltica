# Operator UI architecture

## Data boundary

[Pages](src/app) use [query hooks](src/lib/hooks) over the [gateway client](src/lib/api). Generated types describe the [wire contract](frontend-api.yaml); they do not validate responses. Validate JSON before caching it and keep transport failures distinct from [strategy diagnostics](src/lib/api/errors.ts).

Treat adapter discovery and provider setup separately: a schema describes possible settings; an instance is a live resource with dependencies. Use the [shared lifecycle contract](../docs/control-plane.md) before interpreting writes or revision usage.

## Rendering and acceptance

The server layout supplies the page shell. [Client providers](src/components/providers) own hydration, theme and feedback across routes. Keep route-only forms and helpers with their route. The editor’s [shared code components](src/components/code) isolate browser-only behavior.

Use [palette onboarding](docs/theme-onboarding.md) for visual tokens and [UI acceptance](docs/ui-e2e.md) for operator flows. The [browser deployment boundary](docs/operations.md) applies when changing gateways.
