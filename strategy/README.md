# Meltica strategy registry

The [manifest](registry.json) selects versioned JavaScript bundles. Start with a registered [example](noop), then [prepare and verify a revision](CONTRIBUTING.md) and follow [activation and retirement](../docs/operations.md#strategy-activation-and-retirement). Loose JavaScript files are neither discovered on refresh nor safe from garbage collection.

Use the [shared terms](../docs/glossary.md) for aliases and pins. The [gateway](../backend/README.md#local-start) reads a configured copy rather than assuming this checkout is active.
