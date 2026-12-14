import { HttpResponse } from 'msw';

export async function documentResponse(
  request: Request,
  text: string,
  media: 'application/json' | 'application/x-ndjson',
  canCompress = true,
): Promise<HttpResponse<string | ArrayBuffer>> {
  const headers = { Vary: media === 'application/json' ? 'Accept, Accept-Encoding' : 'Accept' };
  const offers =
    request.headers
      .get('Accept')
      ?.replace(/"([^"\\]|\\.)*("|$)/g, '""')
      .split(',') ?? [];
  if (!canCompress || !offers.some((value) => value.trim().toLowerCase() === 'application/gzip')) {
    return HttpResponse.text(text, { headers: { ...headers, 'Content-Type': media } });
  }
  const stream = new Response(text).body!.pipeThrough(new CompressionStream('gzip'));
  return HttpResponse.arrayBuffer(await new Response(stream).arrayBuffer(), {
    headers: { ...headers, 'Content-Type': 'application/gzip' },
  });
}
