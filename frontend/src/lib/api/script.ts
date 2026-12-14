import { ApiError } from './errors';
import { requestText, type TextRequestOptions } from './http';

// Snapshot previews and the installed editor both consume a full revision.
// A range can be valid UTF-8 without being a complete script.
export async function readScript(
  hash: string,
  request: Pick<TextRequestOptions, 'path' | 'signal' | 'searchParams'>,
) {
  if (!globalThis.crypto?.subtle) {
    throw new Error(
      'Script verification requires Web Crypto. Open the console on localhost or HTTPS.',
    );
  }
  const raw = await requestText({ ...request, authenticatedRead: true, expectedStatus: 200 });
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(raw));
  const bytes = Array.from(new Uint8Array(digest), (n) => n.toString(16).padStart(2, '0')).join('');
  if ('sha256:' + bytes !== hash) {
    throw new ApiError('The script does not match the reviewed SHA-256.', { status: 200 });
  }
  return raw;
}
