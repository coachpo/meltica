import { cp } from 'node:fs/promises';

// Next traces server dependencies but leaves static files to a CDN by default.
// Keep the preview and container on the same self-contained artifact.
for (const directory of ['public', '.next/static']) {
  await cp(directory, '.next/standalone/' + directory, { recursive: true });
}
