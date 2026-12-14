# Source-owned strategy metadata

An upload can describe a revision twice: in the request and in the module. If they disagree, the registry can identify different code from the code the author intended to publish.

Use the module’s exported metadata as the sole source of identity. The upload carries the source; clients cannot repair incomplete metadata with request fields. Alias changes require an explicit decision.

When [editing a module](../../backend/internal/app/lambda/js/registry.go), the selected target must already exist and match the name declared in the source. Registering identical bytes preserves their existing version, origin and contract. [Git sources](0005-strategy-sources.md) declare distribution tags and contract versions in their manifest; a distribution tag need not be the module's build tag.
