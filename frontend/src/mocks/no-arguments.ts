import { HttpResponse } from 'msw';

// No target, confirmation or other option can be supplied in a path-only command.
export async function unexpectedArguments(request: Request) {
  const text = await request.text();
  if (/^[ \t\r\n]*(?:\{[ \t\r\n]*\}[ \t\r\n]*)?$/.test(text)) return;
  return HttpResponse.json(
    { status: 'error', error: 'action does not accept body fields' },
    { status: 400 },
  );
}
