import { authorizeRemoval, sourceHandlers, digest, type SourceAuthorization } from './sources';
import { instanceSpecSchema } from '@/lib/api/schemas';
import { http, HttpResponse } from 'msw';
import { z } from 'zod';
import type { CleanupReceipt, StrategyRegistryExport } from '@/lib/types';
import { validAlias } from '@/lib/strategy-selector';

const targets = z.array(z.string()).optional();
const refreshRequest = z.strictObject({
  registryRevision: z.string().optional(),
  strategies: targets,
  hashes: targets,
});
const tagRequest = z.strictObject({
  hash: z.string().min(1),
  refresh: z.boolean().optional(),
  registryRevision: z.string().optional(),
});

// An isolated manifest with a valid module named sha256. This is a
// registry fixture, never a source of executable code in the console.
export function registryHandlers(authorize: SourceAuthorization, cleanupIncomplete = false) {
  const root = 'http://127.0.0.1:8880/strategies';
  const hex = 'a'.repeat(64),
    hash = 'sha256:' + hex;
  const entry: StrategyRegistryExport['registry'][string] = {
    tags: { latest: hash, v1: hash },
    hashes: {
      [hash]: {
        origin: { kind: 'local' },
        contract: 1,
        tag: 'v1',
        path: 'sha256/' + hex + '/sha256.js',
      },
    },
  };
  const registry: StrategyRegistryExport['registry'] = { sha256: entry };
  const manifestRevision = () => digest(registry);
  return [
    ...sourceHandlers(authorize, registry),
    http.post(root + '/refresh', async ({ request }) => {
      const denied = authorize(request);
      if (denied) return denied;
      const parsed = refreshRequest.safeParse(await request.json());
      if (!parsed.success || new URL(request.url).search)
        return HttpResponse.json({ error: 'invalid refresh request' }, { status: 400 });
      const input = parsed.data;
      if (!input?.registryRevision)
        return HttpResponse.json(
          { error: 'review the registry before refreshing' },
          { status: 428 },
        );
      if (input.registryRevision !== manifestRevision())
        return HttpResponse.json(
          { error: 'strategy registry changed; review this refresh again' },
          { status: 412 },
        );
      const selected = [...(input.strategies ?? []), ...(input.hashes ?? [])];
      return HttpResponse.json({
        status: selected.length ? 'partial_refresh' : 'refreshed',
        results: [...new Set(selected)]
          .sort()
          .map((selector) => ({ selector, reason: 'unmatched' })),
      });
    }),
    http.post('http://127.0.0.1:8880/strategy/instances', async ({ request }) => {
      const denied = authorize(request);
      if (denied) return denied;
      const parsed = instanceSpecSchema.safeParse(await request.json());
      if (!parsed.success) return HttpResponse.json({ error: 'invalid instance' }, { status: 400 });
      const { id, strategy, scope } = parsed.data;
      if (
        !registry.sha256 ||
        strategy.identifier !== 'sha256' ||
        (strategy.hash && strategy.hash !== hash)
      )
        return HttpResponse.json({ error: 'strategy module not found' }, { status: 404 });
      if (strategy.contract !== undefined && strategy.contract !== 1)
        return HttpResponse.json(
          { error: 'registered script uses a different contract' },
          { status: 400 },
        );
      const providers = Object.keys(scope);
      if (providers.some((name) => name !== 'binance-spot'))
        return HttpResponse.json({ error: 'provider not found' }, { status: 400 });
      const instance = {
        id,
        strategy: {
          ...strategy,
          contract: 1,
          hash,
          tag: 'v1',
          selector: strategy.selector ?? strategy.identifier,
        },
        scope,
        baseline: false,
        providers,
        aggregatedSymbols: scope['binance-spot'].symbols,
        running: false,
        pendingStop: false,
        openOrders: 0,
        originId: crypto.randomUUID(),
        links: { self: '/strategy/instances/' + encodeURIComponent(id) },
      };
      return HttpResponse.json(instance, { status: 201 });
    }),
    http.get(root + '/registry', () =>
      HttpResponse.json({
        registryRevision: manifestRevision(),
        registry,
        usage: [],
      }),
    ),
    http.delete(root + '/modules/sha256', async ({ request }) => {
      const denied = await authorizeRemoval(request, authorize);
      if (denied) return denied;
      if (!registry.sha256)
        return HttpResponse.json({ error: 'strategy module not found' }, { status: 404 });
      delete registry.sha256;
      if (cleanupIncomplete)
        return HttpResponse.json<CleanupReceipt>(
          {
            status: 'error',
            error: 'revision_cleanup_incomplete',
            message:
              'Removed from registry. Verify the listed local files. Do not repeat the deletion.',
            details: { selector: 'sha256', remainingHashes: [hash] },
          },
          { status: 409 },
        );
      return new HttpResponse(null, { status: 204 });
    }),
    http.put(root + '/modules/:name/tags/:tag', async ({ params, request }) => {
      const denied = authorize(request);
      if (denied) return denied;
      const name = String(params.name).toLowerCase(),
        tag = String(params.tag);
      const parsed = tagRequest.safeParse(await request.json());
      if (!parsed.success || new URL(request.url).search || !validAlias(name, tag))
        return HttpResponse.json({ error: 'invalid registry tag or hash' }, { status: 400 });
      const input = parsed.data;
      if (input.refresh !== false && !input.registryRevision)
        return HttpResponse.json(
          { error: 'review the registry before refreshing' },
          { status: 428 },
        );
      if (input.registryRevision && input.registryRevision !== manifestRevision())
        return HttpResponse.json(
          { error: 'strategy registry changed; review this refresh again' },
          { status: 412 },
        );
      if (!registry.sha256 || name !== 'sha256' || input.hash !== hash)
        return HttpResponse.json({ error: 'strategy module not found' }, { status: 404 });
      const previousHash = Object.hasOwn(entry.tags, tag) ? entry.tags[tag] : '';
      entry.tags = { ...entry.tags, [tag]: hash };
      return HttpResponse.json({
        status: 'tag_assigned',
        strategy: name,
        tag,
        hash,
        previousHash,
        refresh: input.refresh ?? true,
      });
    }),
  ];
}
