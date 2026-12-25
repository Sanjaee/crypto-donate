const SATS_PER_BTC = 100_000_000;

// USD amounts are stored internally as integer cents (e.g. 100 = $1.00 USD).
export function formatUSDValue(cents: number | null | undefined): string {
  if (cents === null || cents === undefined || Number.isNaN(cents)) return "0.00";
  const neg = cents < 0;
  const abs = Math.round(Math.abs(cents));
  const whole = Math.floor(abs / 100);
  const rem = abs % 100;
  return `${neg ? "-" : ""}${whole}.${String(rem).padStart(2, "0")}`;
}

export function formatUSD(cents: number | null | undefined): string {
  if (cents === null || cents === undefined || Number.isNaN(cents)) return "-";
  const neg = cents < 0;
  return `${neg ? "-" : ""}$${formatUSDValue(Math.abs(cents))} USD`;
}

export function usdToCents(usdInput: string | number): number {
  const cleaned = String(usdInput).trim().replace(/,/g, ".");
  if (!cleaned) return 0;
  const parsed = Number(cleaned);
  if (!Number.isFinite(parsed) || parsed <= 0) return 0;
  return Math.round(parsed * 100);
}

// Strips letters, currency labels (e.g. "$25.00 USD" -> "25.00"), and extra dots.
export function sanitizeDecimalInput(raw: string, maxDecimals = 2): string {
  const normalized = raw.replace(/,/g, ".").replace(/[^0-9.]/g, "");
  const dotIdx = normalized.indexOf(".");
  if (dotIdx === -1) return normalized;
  const intPart = normalized.slice(0, dotIdx);
  const fracPart = normalized.slice(dotIdx + 1).replace(/\./g, "").slice(0, maxDecimals);
  return `${intPart}.${fracPart}`;
}

// Preserves exact decimal strings returned by Zacrypt; falls back to currency-appropriate precision.
export function formatCryptoString(
  amount: string | number | null | undefined,
  currency?: string,
): string {
  const cur = (currency || "BTC").toUpperCase();
  const fallbackDecimals = cur === "BTC" ? 8 : cur === "USDC" || cur === "USDT" ? 2 : 6;
  if (typeof amount === "string") {
    const trimmed = amount.trim();
    if (trimmed !== "" && /^[0-9]+(\.[0-9]+)?$/.test(trimmed)) {
      return trimmed;
    }
    const parsed = Number(trimmed);
    if (Number.isFinite(parsed)) {
      return parsed.toFixed(fallbackDecimals);
    }
    return (0).toFixed(fallbackDecimals);
  }
  if (typeof amount === "number" && Number.isFinite(amount)) {
    return amount.toFixed(fallbackDecimals);
  }
  return (0).toFixed(fallbackDecimals);
}

// Amounts stored as integer satoshis displayed in 8-decimal BTC format.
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
