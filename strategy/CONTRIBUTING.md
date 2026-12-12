# Publishing a strategy bundle

## Revision preparation

1. Export metadata and a factory as in the [registered examples](registry.json). Use a version-like build tag. Follow the [metadata validator](../backend/internal/app/lambda/strategies/validation.go); keep callbacks deterministic and nonblocking because each module instance serializes execution.
2. From `strategy/`, hash the final JS bytes with `shasum -a 256 path/to/strategy.js`. Follow the [layout contract](gc.js) for the name and digest directory. Include the file, hash entry and tag updates in one change. Keep agent instructions out of revision directories.
3. Promote tags through a PR for an auditable history. Keep `latest` on the newest stable digest. Retain the previous revision for rollback until its pins have been checked.

## Verification

Check every changed alias resolves through the manifest to an existing file whose SHA-256 digest matches both its directory and the registered hash. Apply the [cross-unit merge checks](../CONTRIBUTING.md#验证改动).

Only for authorized pruning, review all unregistered JS files first, then run `node gc.js` from this directory. The [script](gc.js) deletes unreferenced JavaScript and empty directories; it is not a dry run.
