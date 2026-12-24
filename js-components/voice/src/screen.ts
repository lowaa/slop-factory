// keepScreenOn stops the device from locking itself, which would take the
// microphone away, until the returned function is called. A browser that
// can't, or won't on a low battery, is left to do as it does.
export function keepScreenOn(): () => void {
  let done = false;
  let lock: WakeLockSentinel | undefined;
  const wakeLock = navigator.wakeLock as WakeLock | undefined;
  wakeLock?.request("screen").then(
    held => {
      lock = held;
      if (done) void held.release();
    },
    () => { /* the screen may lock */ },
  );
  return () => {
    done = true;
    void lock?.release();
  };
}
