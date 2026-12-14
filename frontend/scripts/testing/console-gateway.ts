import type { ChildProcessByStdio } from 'node:child_process';
import type { Readable, Writable } from 'node:stream';
import { createInterface } from 'node:readline';

type ConsoleChild = ChildProcessByStdio<Writable, Readable, null>;
type Endpoint = { url: string; sourceUrl: string };

// A Playwright timeout does not cancel the underlying process. Bound the
// handshake and EOF cleanup separately; neither timer covers the test itself.
export async function withConsoleGateway(
  child: ConsoleChild,
  run: (address: Endpoint) => Promise<void>,
  { startupMs, shutdownMs } = { startupMs: 40_000, shutdownMs: 10_000 },
) {
  const lines = createInterface({ input: child.stdout });
  let log = '';
  let stopping = false;
  let early = false;
  // Other writers can keep stdout open after the gateway itself has exited.
  child.once('exit', () => {
    early = !stopping;
  });
  const closed = new Promise<{
    code: number | null;
    signal: NodeJS.Signals | null;
  }>((resolve) => {
    child.once('close', (code, signal) => resolve({ code, signal }));
  });
  const errors: unknown[] = [];
  let startup: ReturnType<typeof setTimeout> | undefined;
  try {
    const endpoint = await new Promise<Endpoint>((resolve, reject) => {
      startup = setTimeout(
        () => reject(Error('Test gateway did not become ready in time.')),
        startupMs,
      );
      child.once('error', reject);
      lines.on('line', (line: string) => {
        const ready = /^MELTICA_CONSOLE_READY (http:\/\/127\.0\.0\.1:\d+) (file:\/\/\/\S+)$/.exec(
          line,
        );
        if (ready) resolve({ url: ready[1], sourceUrl: ready[2] });
        else log += line + '\n';
      });
      lines.once('close', () =>
        reject(Error('Test gateway did not provide a local endpoint.\n' + log)),
      );
    });
    clearTimeout(startup);
    await run(endpoint);
  } catch (error) {
    errors.push(error);
  } finally {
    clearTimeout(startup);
    stopping = true;
    child.stdin.end();
    const shutdown = setTimeout(() => {
      errors.push(Error('Test gateway did not shut down after EOF.'));
      if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      child.stdout.destroy();
    }, shutdownMs);
    const { code, signal } = await closed;
    clearTimeout(shutdown);
    lines.close();
    if (code !== 0 || early)
      errors.push(
        Error(
          'Test gateway exited' +
            (early ? ' before release' : '') +
            ': ' +
            (code ?? signal) +
            '\n' +
            log,
        ),
      );
  }
  if (errors.length === 1) throw errors[0];
  if (errors.length) throw new AggregateError(errors, errors.map((e) => String(e)).join('\n'));
}
