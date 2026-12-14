import { unexpectedArguments } from './no-arguments';
import { createHash } from 'node:crypto';
import { http, HttpResponse, type PathParams } from 'msw';
import { z } from 'zod';
import type {
  SourceReview,
  StrategySource,
  StrategyGitOrigin,
  StrategyRegistryExport,
} from '@/lib/types';
import { sourceSubscriptionSchema, registrationSchema } from '@/lib/api/source-schemas';

export type SourceAuthorization = (
  request: Request,
  step?: 'read' | 'review' | 'write',
) => Response | undefined;
// A rejected body cannot advance the control revision.
export async function authorizeRemoval(request: Request, auth: SourceAuthorization) {
  return auth(request, 'review') ?? (await unexpectedArguments(request)) ?? auth(request);
}

export const digest = (data: unknown) =>
  'sha256:' +
  createHash('sha256')
    .update(typeof data === 'string' ? data : JSON.stringify(data))
    .digest('hex');

// A single synthetic tree exercises the wire contract. Real multi-commit
// Git, alias placement and JS execution are verified by the Go fixtures.
export const script =
  '\ufeffmodule.exports={metadata:{name:"pulse-count",tag:"inside",displayName:"Events",events:["Trade"],config:[]},create(){let pulses=0;return {onTrade(){pulses++}}}};\r\n';
const hash = digest(script),
  name = 'pulse-count',
  tag = 'edition',
  aliases = [tag, 'latest'];
const base = 'http://127.0.0.1:8880/strategies/sources';
const fail = (status: number, error: string) =>
  HttpResponse.json({ status: 'error', error }, { status });
const commit = '3'.repeat(40);
type Registry = StrategyRegistryExport['registry'];

export function sourceHandlers(auth: SourceAuthorization, registry: Registry) {
  const items = new Map<string, StrategySource>();
  const find = (params: PathParams) => items.get(String(params.id));
  const missing = () => fail(404, 'strategy source not found');
  const stale = () => fail(409, 'strategy source changed; review its snapshot again');
  const offer = (source: StrategySource) => {
    const entry = registry[name];
    const owner = entry?.owner;
    const conflict =
      owner && (owner.repositoryUrl !== source.repositoryUrl || owner.ref !== source.ref)
        ? owner
        : undefined;
    return {
      name,
      hash,
      contract: 1,
      tag,
      aliases,
      registered: !!entry?.hashes[hash],
      registeredContract: entry?.hashes[hash]?.contract,
      requiresClaim: !owner,
      aliasTargets: entry?.tags ?? {},
      latestHash: entry?.tags.latest,
      compatible: !entry?.hashes[hash] || entry.hashes[hash].contract === 1,
      conflict,
    };
  };
  function registration(write: boolean) {
    return async ({ params, request }: { params: PathParams; request: Request }) => {
      const denied = auth(request, write ? 'write' : 'review');
      if (denied) return denied;
      const source = find(params);
      if (!source) return missing();
      const parsed = registrationSchema
        .extend({ key: z.string().optional() })
        .safeParse(await request.json());
      if (!parsed.success) return fail(400, 'invalid selection');
      const { key, ...data } = parsed.data;
      if (
        source.commit !== data.commit ||
        source.syncRevision !== data.syncRevision ||
        data.registryRevision !== digest(registry)
      )
        return stale();
      const row = offer(source);
      if (!row.compatible) return fail(409, 'registered script uses a different contract');
      if (row.conflict) return fail(409, 'strategy "pulse-count" belongs to ' + row.conflict.name);
      if (
        data.revisions.length !== 1 ||
        data.revisions[0].name !== name ||
        data.revisions[0].hash !== hash
      )
        return fail(422, 'selected revision is absent from the source snapshot');
      const origin: StrategyGitOrigin = {
        kind: 'git',
        name: source.name!,
        repositoryUrl: source.repositoryUrl,
        ref: source.ref,
        id: source.id,
        commit,
      };
      const install = {
        tag,
        contract: 1,
        origin,
        path: name + '/' + hash.slice(7) + '/' + name + '.js',
      };
      const entry = registry[name] ?? {
        owner: origin,
        tags: { latest: hash, [tag]: hash },
        hashes: { [hash]: install },
      };
      const controlRevision = request.headers.get('X-Meltica-Revision')!;
      const plan: SourceReview = {
        source,
        controlRevision,
        registryRevision: data.registryRevision,
        nextRegistryRevision: digest({ ...registry, [name]: entry }),
        key: digest({ data, source, controlRevision }),
        claims: row.registered ? [] : [name],
        revisions: [
          {
            name,
            hash,
            tag,
            contract: 1,
            origin: entry.hashes[hash].origin,
            added: !row.registered,
          },
        ],
        aliases: row.registered ? [] : aliases.map((tag) => ({ name, hash, tag })),
        kept: [],
        affected: [],
      };
      if (write) {
        if (key !== plan.key) return stale();
        registry[name] = entry;
      } else if (key) return fail(400, 'unexpected key');
      return HttpResponse.json(plan);
    };
  }
  return [
    http.get(
      base,
      ({ request }) =>
        auth(request, 'read') ??
        HttpResponse.json({ contracts: [1, 2], sources: [...items.values()] }),
    ),
    http.post(base, async ({ request }) => {
      const denied = auth(request);
      if (denied) return denied;
      const parsed = sourceSubscriptionSchema.safeParse(await request.json());
      if (!parsed.success) return fail(422, 'invalid source');
      const { repositoryUrl, ref } = parsed.data;
      if (
        [...items.values()].some(
          (s) => s.repositoryUrl === repositoryUrl && s.ref === (ref || 'HEAD'),
        )
      )
        return fail(409, 'strategy repository and ref already configured');
      const source: StrategySource = {
        id: crypto.randomUUID(),
        kind: 'git',
        repositoryUrl,
        ref: ref || 'HEAD',
        syncRevision: 0,
      };
      items.set(source.id, source);
      return HttpResponse.json(source, { status: 201 });
    }),
    http.post(base + '/:id/sync', async ({ params, request }) => {
      const denied = auth(request, 'review');
      if (denied) return denied;
      const source = find(params);
      if (!source) return missing();
      const body = z
        .strictObject({ syncRevision: z.int().nonnegative() })
        .safeParse(await request.json());
      if (!body.success) return fail(428, 'review the source before syncing');
      if (body.data.syncRevision !== source.syncRevision) return stale();
      source.syncRevision++;
      if (source.ref === 'main') source.ref = 'refs/heads/main';
      source.syncedAt = Date.UTC(2026, 1, 1, 0, 0, source.syncRevision);
      source.name = 'Source fixture';
      source.commit = commit;
      return HttpResponse.json(source);
    }),
    http.get(base + '/:id/snapshot', ({ params, request }) => {
      const denied = auth(request, 'read');
      if (denied) return denied;
      const source = find(params);
      if (!source) return missing();
      return HttpResponse.json({
        source,
        registryRevision: digest(registry),
        contracts: [1, 2],
        revisions: source.commit ? [offer(source)] : [],
      });
    }),
    http.get(base + '/:id/script', ({ params, request }) => {
      const denied = auth(request, 'read');
      if (denied) return denied;
      const source = find(params);
      const query = new URL(request.url).searchParams;
      if (!source) return missing();
      if (!source.commit || query.get('commit') !== source.commit) return stale();
      if (query.get('name') !== name || query.get('hash') !== hash) return missing();
      return HttpResponse.arrayBuffer(new TextEncoder().encode(script).buffer, {
        headers: {
          'Content-Type': 'text/plain; charset=utf-8',
          'Accept-Ranges': 'bytes',
          'X-Content-Type-Options': 'nosniff',
          'Content-Disposition': 'attachment; filename="strategy.js"',
          'Cache-Control': 'private, no-store',
        },
      });
    }),
    http.delete(base + '/:id', async ({ params, request }) => {
      const denied = await authorizeRemoval(request, auth);
      if (denied) return denied;
      const source = find(params);
      if (!source) return missing();
      if (new URL(request.url).searchParams.get('syncRevision') !== String(source.syncRevision))
        return stale();
      items.delete(source.id);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post(base + '/:id/review', registration(false)),
    http.post(base + '/:id/register', registration(true)),
  ];
}
