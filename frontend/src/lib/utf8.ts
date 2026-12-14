// Blob.text and Response.text silently repair malformed input and drop the
// UTF-8 signature. For source files those bytes are part of the revision.
export async function readUtf8(input: Blob | Response, format: 'raw' | 'json') {
  return decodeUtf8(await input.arrayBuffer(), format);
}

export function decodeUtf8(bytes: ArrayBuffer, format: 'raw' | 'json') {
  try {
    return new TextDecoder('utf-8', { fatal: true, ignoreBOM: format === 'raw' }).decode(bytes);
  } catch (cause) {
    throw new Error('Invalid UTF-8. Check the original file or response.', { cause });
  }
}
