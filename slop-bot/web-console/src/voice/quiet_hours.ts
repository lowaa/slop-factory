const minutes = (time: string) => {
  const [hour, minute] = time.split(":").map(Number);
  return hour * 60 + minute;
};

export interface Quiet {
  // When it ends, such as "07:00".
  until: string;
}

// quietAt reports whether hours such as "22:00-07:00" are quiet at a moment,
// by this device's clock. The end is no longer quiet.
export function quietAt(hours: string, now: Date): Quiet | undefined {
  if (!hours) return undefined;
  const [from, until] = hours.split("-");
  const at = now.getHours() * 60 + now.getMinutes();
  const overnight = minutes(from) > minutes(until);
  const quiet = overnight ? at >= minutes(from) || at < minutes(until) : at >= minutes(from) && at < minutes(until);
  return quiet ? { until } : undefined;
}

// untilNextMinute is how long quiet hours can't begin or end for.
export function untilNextMinute(now: Date) {
  return 60_000 - (now.getSeconds() * 1000 + now.getMilliseconds());
}
