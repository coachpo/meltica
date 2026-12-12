# Changelog

## 未归入版本标签

- The UI can send a bearer token. Staging, production and CI gateway configurations require one. With authentication configured, control-plane writes reject missing or invalid tokens while reads remain available.
- An unregistered strategy in a context backup is rejected before the restore changes running resources.
- Invalid risk limits can prevent gateway startup before database migration.
- Provider metadata omits sensitive settings. A warning identifies providers whose raw configuration contains sensitive keys when saving snapshots.
