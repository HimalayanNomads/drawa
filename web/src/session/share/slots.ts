/** Runs at most `most` jobs at once; the rest wait their turn, oldest first. */
export function slots(most: number) {
  let running = 0;
  const waiting: (() => void)[] = [];
  return async <T>(job: () => Promise<T>): Promise<T> => {
    if (running < most) running++;
    else await new Promise<void>(go => waiting.push(go)); // handed a finished job's slot, so nobody slips in between
    try {
      return await job();
    } finally {
      const next = waiting.shift();
      if (next) next();
      else running--;
    }
  };
}

/** `most` calls at once, and one of those slots never goes to a named command: they can run for an hour, and a guest
 *  must still be able to read a file meanwhile. */
export function relaySlots(most: number) {
  const any = slots(most);
  const commands = slots(most - 1);
  return (tool?: string) =>
    tool === 'run_named_command' ? <T>(job: () => Promise<T>) => commands(() => any(job)) : any;
}
