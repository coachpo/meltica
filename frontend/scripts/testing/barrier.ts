// A controlled handoff between a test and an in-flight handler.
// Both the Node 20 runner and browser tests need the same primitive.
export function barrier() {
  let release!: () => void;
  const ready = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { ready, release };
}
