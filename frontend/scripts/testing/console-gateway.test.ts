// @vitest-environment node
import { once } from 'node:events';
import { spawn } from 'node:child_process';
import { expect, it, vi } from 'vitest';
import { withConsoleGateway, withConsoleTemplate } from './console-gateway';

const ready = 'MELTICA_CONSOLE_READY http://127.0.0.1:3100 file:///tmp/local-fixture';
const printReady = 'console.log(' + JSON.stringify(ready) + ');';
const start = (program: string) =>
  spawn(process.execPath, ['-e', program], { stdio: ['pipe', 'pipe', 'inherit'] });

it('passes only a loopback endpoint, ends the input stream and waits for clean exit', async () => {
  const child = start(printReady + 'process.stdin.resume()');
  const open = vi.fn(async () => {
    expect(child.exitCode).toBeNull();
  });
  await withConsoleGateway(child, open);
  expect(open).toHaveBeenCalledExactlyOnceWith({
    url: 'http://127.0.0.1:3100',
    sourceUrl: 'file:///tmp/local-fixture',
  });
  expect(child.exitCode).toBe(0);
});

it('does not open a gateway or leave a child waiting on its pipe if readiness stalls', async () => {
  const child = start('process.stdin.resume()');
  const open = vi.fn();
  await expect(
    withConsoleGateway(child, open, { startupMs: 60, shutdownMs: 2000 }),
  ).rejects.toThrow('did not become ready');
  expect(open).not.toHaveBeenCalled();
  expect(child.exitCode).toBe(0);
});

it('does not use a nonlocal banner', async () => {
  const child = start(printReady.replace('127.0.0.1', 'other.invalid'));
  const open = vi.fn();
  await expect(withConsoleGateway(child, open)).rejects.toThrow('did not provide a local endpoint');
  expect(open).not.toHaveBeenCalled();
  expect(child.exitCode).toBe(0);
});

it('fails cleanup on a hung process and waits for its termination', async () => {
  const child = start(printReady + 'setInterval(()=>{},1000);process.stdin.resume()');
  const open = vi.fn();
  await expect(
    withConsoleGateway(child, open, { startupMs: 2000, shutdownMs: 75 }),
  ).rejects.toThrow('did not shut down after EOF');
  expect(open).toHaveBeenCalledOnce();
  expect(child.exitCode !== null || child.signalCode !== null).toBe(true);
});

it('preserves both the test failure and the gateway failure', async () => {
  const child = start(
    printReady + 'process.stdin.on("end",()=>{process.exitCode=9});process.stdin.resume()',
  );
  const use = async () => {
    throw Error('probe failed');
  };
  await expect(withConsoleGateway(child, use)).rejects.toThrow(
    /probe failed[\s\S]*Test gateway exited: 9/,
  );
  expect(child.exitCode).toBe(9);
});

it('treats exit before release as a failure even if another writer still has stdout', async () => {
  const child = start(
    printReady +
      'require("node:child_process").spawn(process.execPath,["-e","setTimeout(()=>{},200)"],{stdio:["ignore","inherit","ignore"]}).unref()',
  );
  const ended = once(child, 'exit');
  await expect(
    withConsoleGateway(child, async () => {
      await ended;
    }),
  ).rejects.toThrow('exited before release: 0');
  expect(child.exitCode).toBe(0);
});

it('reports failure to spawn the fixture instead of waiting for a banner', async () => {
  const child = spawn(process.execPath + '-unavailable-fixture-' + process.pid, [], {
    stdio: ['pipe', 'pipe', 'inherit'],
  });
  const open = vi.fn();
  await expect(withConsoleGateway(child, open)).rejects.toThrow(/ENOENT/);
  expect(open).not.toHaveBeenCalled();
});

it('waits for the template owner and releases it after the last gateway', async () => {
  const child = start(
    'console.log("MELTICA_CONSOLE_TEMPLATE_READY 127.0.0.1:41238");process.stdin.resume()',
  );
  const addresses: string[] = [];
  await withConsoleTemplate(child, async (address) => {
    expect(child.exitCode).toBeNull();
    addresses.push(address);
  });
  expect(addresses).toEqual(['127.0.0.1:41238']);
  expect(child.exitCode).toBe(0);
});

it('does not use a gateway banner or a database URL as a template endpoint', async () => {
  const child = start(
    printReady + 'console.log("MELTICA_CONSOLE_TEMPLATE_READY postgres://localhost:5432/other");',
  );
  const use = vi.fn();
  await expect(withConsoleTemplate(child, use)).rejects.toThrow('did not provide a local endpoint');
  expect(use).not.toHaveBeenCalled();
});

it('propagates a template failure even after a successful gateway', async () => {
  const child = start(
    'console.log("MELTICA_CONSOLE_TEMPLATE_READY [::1]:41239");' +
      'process.stdin.on("end",()=>{process.exitCode=7});process.stdin.resume()',
  );
  const use = vi.fn();
  await expect(withConsoleTemplate(child, use)).rejects.toThrow('Test database exited: 7');
  expect(use).toHaveBeenCalledExactlyOnceWith('[::1]:41239');
});
