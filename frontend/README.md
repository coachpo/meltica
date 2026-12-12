# Meltica Client

This browser client controls a running Meltica gateway. Start the [local stack](../docs/operations.md#local-stack) with a disposable gateway when testing changes.

## Local start

Use pnpm 10.20.0 or newer. Choose a Node.js release supported by both Next.js and the test toolchain in the [lockfile](pnpm-lock.yaml); the image’s Node major alone is not a sufficient check. If pnpm reports `ERR_PNPM_IGNORED_BUILDS`, obtain a decision on the listed dependency builds before proceeding, even if `node_modules` exists.

```bash
cd frontend
pnpm install --frozen-lockfile
pnpm dev
```

Open [the dashboard](http://localhost:3000). Set `NEXT_PUBLIC_API_URL` in `.env.local` before starting if your gateway differs from the [client default](src/lib/api/http.ts). For images see [deployment](docs/operations.md).

[Architecture and guides](ARCHITECTURE.md) · [Contributing](CONTRIBUTING.md) · [UI acceptance](docs/ui-e2e.md)
