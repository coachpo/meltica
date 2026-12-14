import { cookies, headers } from 'next/headers';
import { cache } from 'react';
import { languageCookie, preferredLanguage, presentation, type Message } from '@/lib/locale';

// Share one locale across the server-rendered layout and streamed page
// metadata. A language switch must not invalidate an in-progress form.
export const requestLocale = cache(async () => {
  const [prefs, request] = await Promise.all([cookies(), headers()]);
  return presentation(
    preferredLanguage(prefs.get(languageCookie)?.value, request.get('accept-language')),
  );
});

export async function pageTitle(title: Message) {
  return { title: (await requestLocale()).t(title) };
}
