const SATS_PER_BTC = 100_000_000;

// Amounts are stored internally as integer satoshis and displayed strictly in 8-decimal BTC format.
export function formatBTCValue(sats: number | null | undefined): string {
  if (sats === null || sats === undefined || Number.isNaN(sats)) return "0.00000000";
  const neg = sats < 0;
  const abs = Math.round(Math.abs(sats));
  const whole = Math.floor(abs / SATS_PER_BTC);
  const rem = abs % SATS_PER_BTC;
  return `${neg ? "-" : ""}${whole}.${String(rem).padStart(8, "0")}`;
}

export function formatBTC(sats: number | null | undefined): string {
  if (sats === null || sats === undefined || Number.isNaN(sats)) return "-";
  return `${formatBTCValue(sats)} BTC`;
}

export function btcToSats(btcInput: string | number): number {
  const cleaned = String(btcInput).trim().replace(/,/g, ".");
  if (!cleaned) return 0;
  const parsed = Number(cleaned);
  if (!Number.isFinite(parsed) || parsed <= 0) return 0;
  return Math.round(parsed * SATS_PER_BTC);
}

export function formatDate(iso: string | null | undefined): string {
  if (!iso) return "-";
  return new Date(iso).toLocaleDateString("id-ID", {
    day: "2-digit",
    month: "short",
    year: "numeric",
  });
}

export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return "-";
  return new Date(iso).toLocaleString("id-ID", {
    day: "2-digit",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}
