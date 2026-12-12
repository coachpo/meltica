# Browser deployment

Set the gateway URL at build time. [Next.js inlines public variables](https://nextjs.org/docs/app/guides/environment-variables#bundling-environment-variables-for-the-browser); setting an environment variable on an existing container does not retarget the browser bundle. Do not put private credentials in public variables.

From `frontend/`, set `NEXT_PUBLIC_API_URL` to a browser-reachable URL, then build and run the [standalone image](../Dockerfile):

```bash
docker build -t meltica-frontend:local --build-arg NEXT_PUBLIC_API_URL="$NEXT_PUBLIC_API_URL" .
docker run --rm -p 3000:3000 meltica-frontend:local
```

Check the browser’s actual request destination and response, including CORS and HTTPS. If it points at the wrong gateway, rebuild with the intended URL or restore the previous image.
