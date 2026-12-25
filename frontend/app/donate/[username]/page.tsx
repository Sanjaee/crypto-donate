"use client";

import { useCallback, useEffect, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import Link from "next/link";
import { toast } from "sonner";
import { ApiError, publicApi } from "@/lib/api";
import { formatUSD, formatUSDValue, sanitizeDecimalInput, usdToCents } from "@/lib/format";
import type { CryptoCurrency, PublicProfile } from "@/types";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Badge } from "@/components/ui/badge";
import { SiteFooter } from "@/components/site-footer";
import { AlertCircle, CheckCircle2, Loader2, RefreshCw } from "lucide-react";

const MIN_CENTS = 100; // $1.00 USD
const QUICK_AMOUNTS = [100, 500, 1000, 2500];
const MEDIA_OPTIONS = [
  { value: "", label: "No media" },
  { value: "youtube", label: "YouTube" },
  { value: "gif", label: "GIF" },
  { value: "image", label: "Image" },
];

export default function DonatePage() {
  const params = useParams<{ username: string }>();
  const router = useRouter();
  const username = params.username;

  const [profile, setProfile] = useState<PublicProfile | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [amount, setAmount] = useState(MIN_CENTS);
  const [amountInput, setAmountInput] = useState(formatUSDValue(MIN_CENTS));
  const [currencies, setCurrencies] = useState<CryptoCurrency[]>([]);
  const [currenciesLoading, setCurrenciesLoading] = useState(false);
  const [currenciesError, setCurrenciesError] = useState<string | null>(null);
  const [selectedCode, setSelectedCode] = useState("");
  const [mediaType, setMediaType] = useState("");
  const [message, setMessage] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const MAX_MESSAGE = 500;

  const loadProfile = useCallback(() => {
    setLoadError(null);
    setNotFound(false);
    publicApi<PublicProfile>(`/users/${encodeURIComponent(username)}`)
      .then((p) => {
        setProfile(p);
        const minAmt = Math.max(p.minimumDonation || MIN_CENTS, MIN_CENTS);
        setAmount(minAmt);
        setAmountInput(formatUSDValue(minAmt));
      })
      .catch((err) => {
        if (err instanceof ApiError && err.status === 404) {
          setNotFound(true);
        } else {
          setLoadError(
            err instanceof Error ? err.message : "Failed to load creator profile",
          );
        }
      });
  }, [username]);

  useEffect(() => {
    loadProfile();
  }, [loadProfile]);

  const minRequired = Math.max(profile?.minimumDonation || MIN_CENTS, MIN_CENTS);
  const quoteAmountCents = Math.max(amount, minRequired);

  // Fetch live multi-chain currencies & server-side USD -> crypto quotes from Zacrypt.
  useEffect(() => {
    if (!profile) return;
    let cancelled = false;
    const timer = setTimeout(() => {
      setCurrenciesLoading(true);
      setCurrenciesError(null);
      const usdStr = formatUSDValue(quoteAmountCents);
      publicApi<CryptoCurrency[]>(
        `/payments/currencies?amount_usd=${encodeURIComponent(usdStr)}`,
      )
        .then((list) => {
          if (cancelled) return;
          const items = Array.isArray(list) ? list : [];
          setCurrencies(items);
          setSelectedCode((prev) => {
            const current = items.find((c) => c.code === prev);
            if (current && current.meets_minimum !== false) return prev;
            const firstValid = items.find((c) => c.meets_minimum !== false);
            return firstValid?.code || items[0]?.code || "";
          });
        })
        .catch((err) => {
          if (cancelled) return;
          setCurrenciesError(
            err instanceof Error
              ? err.message
              : "Payment methods are temporarily unavailable",
          );
        })
        .finally(() => {
          if (!cancelled) setCurrenciesLoading(false);
        });
    }, 250);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [profile, quoteAmountCents]);

  const selectedCoin =
    currencies.find((c) => c.code === selectedCode) ?? null;

  function selectQuickAmount(cents: number) {
    setAmount(cents);
    setAmountInput(formatUSDValue(cents));
  }

  function handleAmountChange(val: string) {
    const cleaned = sanitizeDecimalInput(val, 2);
    setAmountInput(cleaned);
    setAmount(usdToCents(cleaned));
  }

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!profile) return;
    if (amount < minRequired) {
      toast.error(`Minimum amount is ${formatUSD(minRequired)}`);
      return;
    }
    if (!selectedCoin) {
      toast.error("Please select a cryptocurrency to pay with");
      return;
    }
    if (selectedCoin.meets_minimum === false) {
      toast.error(
        selectedCoin.min_amount_usd
          ? `Minimum for ${selectedCoin.symbol || selectedCoin.currency} is $${selectedCoin.min_amount_usd} USD`
          : `Amount is below minimum for ${selectedCoin.symbol || selectedCoin.currency}`,
      );
      return;
    }
    setSubmitting(true);
    const form = new FormData(e.currentTarget);
    try {
      const result = await publicApi<{ orderId: string }>("/donations", {
        method: "POST",
        body: JSON.stringify({
          username,
          donorName: form.get("donorName"),
          amount,
          currency: selectedCoin.code,
          message: form.get("message"),
          mediaType,
          mediaUrl: form.get("mediaUrl"),
        }),
      });
      router.push(`/payment/${result.orderId}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Something went wrong");
      setSubmitting(false);
    }
  }

  if (notFound) {
    return (
      <div className="flex min-h-screen flex-col">
        <div className="flex flex-1 items-center justify-center p-4">
          <Card className="max-w-sm w-full">
            <CardContent className="p-8 text-center">
              <p className="font-semibold">Creator not found</p>
              <p className="mt-1 text-sm text-muted-foreground">
                Username &quot;{username}&quot; is not registered.
              </p>
              <Button asChild className="mt-4">
                <Link href="/">Go back</Link>
              </Button>
            </CardContent>
          </Card>
        </div>
        <SiteFooter />
      </div>
    );
  }

  if (loadError) {
    return (
      <div className="flex min-h-screen flex-col">
        <div className="flex flex-1 items-center justify-center p-4">
          <Card className="max-w-sm w-full">
            <CardContent className="p-8 text-center">
              <AlertCircle className="mx-auto h-8 w-8 text-destructive" />
              <p className="mt-3 font-semibold">Unable to load creator</p>
              <p className="mt-1 text-sm text-muted-foreground">{loadError}</p>
              <div className="mt-4 flex justify-center gap-2">
                <Button onClick={loadProfile} size="sm">
                  <RefreshCw className="h-4 w-4" /> Retry
                </Button>
                <Button asChild variant="outline" size="sm">
                  <Link href="/">Go back</Link>
                </Button>
              </div>
            </CardContent>
          </Card>
        </div>
        <SiteFooter />
      </div>
    );
  }

  if (!profile) {
    return (
      <div className="flex min-h-screen flex-col">
        <div className="flex flex-1 items-center justify-center">
          <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
        </div>
        <SiteFooter />
      </div>
    );
  }

  return (
    <div className="flex min-h-screen flex-col bg-gradient-to-b from-background to-muted/40">
      <header className="border-b bg-background/80 backdrop-blur">
        <div className="container mx-auto flex max-w-4xl items-center justify-between px-4 py-4">
          <Link href="/" className="font-bold">
            Tip<span className="text-primary">Chain</span>
          </Link>
          <Badge variant="outline">/donate/{profile.username}</Badge>
        </div>
      </header>

      <main className="container mx-auto flex w-full max-w-3xl flex-1 flex-col items-center px-4 py-10">
        <div className="mb-8 w-full max-w-2xl">
          <h1 className="text-3xl font-extrabold">{profile.name}</h1>
          <p className="mt-2 text-muted-foreground">
            Thank you for your support! 💜
          </p>
        </div>

        <Card className="w-full max-w-2xl">
          <CardHeader>
            <CardTitle>Send Support</CardTitle>
            <CardDescription>
              Minimum {formatUSD(minRequired)} · Pay with BTC, SOL, USDC, USDT, or HYPE
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={onSubmit} className="space-y-5">
              <div>
                <Label>Amount (USD)</Label>
                <div className="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {QUICK_AMOUNTS.filter((a) => a >= minRequired).map((a) => (
                    <Button
                      key={a}
                      type="button"
                      variant={amount === a ? "default" : "outline"}
                      onClick={() => selectQuickAmount(a)}
                      className="text-sm font-semibold"
                    >
                      ${formatUSDValue(a)}
                    </Button>
                  ))}
                </div>
                <div className="mt-2">
                  <div className="relative">
                    <span className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-lg font-semibold text-primary">
                      $
                    </span>
                    <Input
                      type="text"
                      inputMode="decimal"
                      value={amountInput}
                      onChange={(e) => handleAmountChange(e.target.value)}
                      onBlur={() => {
                        if (amount > 0) setAmountInput(formatUSDValue(amount));
                      }}
                      placeholder="1.00"
                      className="pl-8 pr-14 text-left text-lg font-semibold"
                    />
                    <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs font-semibold text-muted-foreground">
                      USD
                    </span>
                  </div>
                  {(() => {
                    const secPerUsd =
                      profile.defaultDuration && profile.defaultDuration > 0
                        ? profile.defaultDuration
                        : 10;
                    const calcSec = Math.min(
                      3600,
                      Math.max(
                        secPerUsd,
                        Math.floor((amount * secPerUsd) / 100),
                      ),
                    );
                    return (
                      <p className="mt-1.5 text-xs text-muted-foreground">
                        Media duration: ~{calcSec}s ($1 = {secPerUsd}s)
                      </p>
                    );
                  })()}
                </div>
              </div>

              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <Label>Select cryptocurrency</Label>
                  {currenciesLoading && (
                    <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
                      <Loader2 className="h-3 w-3 animate-spin" /> Updating quote...
                    </span>
                  )}
                </div>

                {currenciesError ? (
                  <div className="rounded-lg border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive">
                    {currenciesError}
                  </div>
                ) : currencies.length === 0 ? (
                  <div className="rounded-lg border bg-muted/40 p-4 text-center text-sm text-muted-foreground">
                    {currenciesLoading
                      ? "Loading live crypto rates..."
                      : "No payment currencies available right now."}
                  </div>
                ) : (
                  <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
                    {currencies.map((coin) => {
                      const isSelected = coin.code === selectedCode;
                      const belowMin = coin.meets_minimum === false;
                      const iconSrc =
                        coin.icon || `/crypto-icons/${coin.code || coin.currency}.svg`;
                      const chainLabel =
                        coin.chain === "solana"
                          ? "Solana"
                          : coin.chain === "hyperevm"
                            ? "HyperEVM"
                            : "Bitcoin";
                      return (
                        <button
                          key={coin.code}
                          type="button"
                          disabled={belowMin}
                          onClick={() => setSelectedCode(coin.code)}
                          className={`relative flex flex-col items-start rounded-xl border p-3 text-left transition-all ${
                            isSelected
                              ? "border-primary bg-primary/5 ring-1 ring-primary"
                              : "hover:border-primary/50 hover:bg-muted/40"
                          } ${belowMin ? "cursor-not-allowed opacity-55" : "cursor-pointer"}`}
                        >
                          <div className="flex w-full items-center justify-between gap-2">
                            <div className="flex items-center gap-2">
                              {/* eslint-disable-next-line @next/next/no-img-element */}
                              <img
                                src={iconSrc}
                                alt={coin.symbol || coin.currency}
                                className="h-6 w-6 rounded-full"
                              />
                              <div>
                                <p className="text-sm font-bold leading-tight">
                                  {coin.symbol || coin.currency}
                                </p>
                                <p className="text-[10px] text-muted-foreground">
                                  {chainLabel}
                                </p>
                              </div>
                            </div>
                            {isSelected && (
                              <CheckCircle2 className="h-4 w-4 text-primary" />
                            )}
                          </div>

                          <div className="mt-2.5 w-full">
                            {coin.estimated_amount ? (
                              <p className="truncate font-mono text-xs font-bold text-foreground">
                                {coin.estimated_amount} {coin.symbol || coin.currency}
                              </p>
                            ) : (
                              <p className="text-xs text-muted-foreground">
                                Quote unavailable
                              </p>
                            )}
                            {coin.price_usd && (
                              <p className="mt-0.5 text-[10px] text-muted-foreground">
                                1 {coin.symbol || coin.currency} ≈ ${coin.price_usd}
                              </p>
                            )}
                            {belowMin && coin.min_amount_usd && (
                              <p className="mt-1 text-[10px] font-medium text-destructive">
                                Min ${coin.min_amount_usd} USD
                              </p>
                            )}
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>

              <div className="space-y-1.5">
                <Label htmlFor="donorName">Your name</Label>
                <Input id="donorName" name="donorName" required maxLength={100} />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between">
                  <Label htmlFor="message">Message</Label>
                  <span
                    className={`text-xs ${
                      message.length >= MAX_MESSAGE
                        ? "font-semibold text-destructive"
                        : "text-muted-foreground"
                    }`}
                  >
                    {message.length}/{MAX_MESSAGE}
                  </span>
                </div>
                <Textarea
                  id="message"
                  name="message"
                  rows={3}
                  maxLength={MAX_MESSAGE}
                  placeholder="Keep streaming!"
                  value={message}
                  onChange={(e) => setMessage(e.target.value)}
                />
              </div>

              <div>
                <Label>Media (optional)</Label>
                <div className="mt-2 flex flex-wrap gap-2">
                  {MEDIA_OPTIONS.map((m) => (
                    <Button
                      key={m.value}
                      type="button"
                      size="sm"
                      variant={mediaType === m.value ? "default" : "outline"}
                      onClick={() => setMediaType(m.value)}
                    >
                      {m.label}
                    </Button>
                  ))}
                </div>
                {mediaType && (
                  <div className="mt-2">
                    <Input
                      name="mediaUrl"
                      placeholder={
                        mediaType === "youtube"
                          ? "https://youtube.com/watch?v=..."
                          : "https://giphy.com/... or an image URL https://..."
                      }
                    />
                  </div>
                )}
              </div>

              <Button
                type="submit"
                size="lg"
                className="w-full"
                disabled={submitting || !selectedCoin || selectedCoin.meets_minimum === false}
              >
                {submitting ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" /> Creating
                    invoice...
                  </>
                ) : (
                  <span className="flex flex-col leading-tight">
                    <span>Pay {formatUSD(amount)}</span>
                    {selectedCoin?.estimated_amount && (
                      <span className="text-[11px] font-normal opacity-90">
                        ≈ {selectedCoin.estimated_amount}{" "}
                        {selectedCoin.symbol || selectedCoin.currency}
                      </span>
                    )}
                  </span>
                )}
              </Button>
            </form>
          </CardContent>
        </Card>
      </main>
      <SiteFooter />
    </div>
  );
}
