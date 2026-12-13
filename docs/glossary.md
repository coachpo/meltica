# Meltica terms

- **Adapter** — an exchange integration and its configuration schema, not a configured account.
- **Instance (lambda)** — one named strategy configuration and its provider/symbol scope. It can exist while stopped.
- **Provider** — a named configuration of an adapter. Multiple providers may use the same adapter.
- **Revision** — one version of a JavaScript module, identified by its source digest. A pin is the revision recorded for an instance.
- **Selector** — a name chooses its default revision, `name:tag` resolves an alias at lookup time, and `name@hash` selects an exact revision.
- **Tag** — a movable alias. `latest` designates the default stable revision, not necessarily the one an instance runs.
