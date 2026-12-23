// The clock of the fixture slices: the instant they are set at, and the notation their times are written in.
// "@13:50" is that time on 2026-11-14 UTC, and "@-2d 14:41" the same time two days earlier.

// liveEpoch is the instant the live browser starts at. The browser runs in UTC.
export const liveEpoch = "2026-11-14T14:41:00Z";

const day0 = 1794614400n; // 2026-11-14T00:00:00Z

// at parses the time notation to unix seconds: "@HH:MM[:SS]" or "@-Nd HH:MM[:SS]".
export function at(notation: string): bigint {
  const match = /^@(?:(-\d+)d )?(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(notation);
  if (match === null) {
    throw new Error(`fixtures: not a time notation: ${notation}`);
  }
  const [, days = "0", hh = "0", mm = "0", ss = "0"] = match;
  return day0 + BigInt(days) * 86400n + BigInt(Number(hh) * 3600 + Number(mm) * 60 + Number(ss));
}
