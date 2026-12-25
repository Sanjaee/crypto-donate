"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import { clientApi, publicApi } from "@/lib/api";
import { formatUSD, formatUSDValue, sanitizeDecimalInput, usdToCents } from "@/lib/format";
import type { CryptoCurrency, Withdrawal } from "@/types";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Loader2, Send, Copy } from "lucide-react";

const MIN_WITHDRAW_CENTS = 100; // $1.00 USD

const statusVariant: Record<
  string,
  "success" | "warning" | "destructive" | "secondary"
> = {
  COMPLETED: "success",
  PROCESSING: "warning",
  PENDING: "warning",
  FAILED: "destructive",
  REJECTED: "secondary",
};

export default function WithdrawForm() {
  const [balance, setBalance] = useState(0);
  const [amount, setAmount] = useState(MIN_WITHDRAW_CENTS);
  const [amountInput, setAmountInput] = useState(formatUSDValue(MIN_WITHDRAW_CENTS));
  const [estimatedBTC, setEstimatedBTC] = useState<string>("");
  const [quoteLoading, setQuoteLoading] = useState(false);
  const [address, setAddress] = useState("");
  const [history, setHistory] = useState<Withdrawal[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);

  useEffect(() => {
    clientApi<{ balance: number }>("/wallet")
      .then((w) => setBalance(w.balance))
      .catch(() => {});
    clientApi<Withdrawal[]>("/withdrawals")
      .then((list) => setHistory(list))
      .catch(() => {});
  }, []);

  // Fetch live BTC conversion estimate from Zacrypt whenever withdrawal USD amount changes.
  useEffect(() => {
    if (amount < MIN_WITHDRAW_CENTS) {
      setEstimatedBTC("");
      return;
    }
    let cancelled = false;
    const timer = setTimeout(() => {
      setQuoteLoading(true);
      publicApi<CryptoCurrency[]>(
        `/payments/currencies?amount_usd=${encodeURIComponent(formatUSDValue(amount))}`,
      )
        .then((list) => {
          if (cancelled) return;
          const btc = list.find(
            (c) => c.code === "BTC" || c.currency === "BTC",
          );
          setEstimatedBTC(btc?.estimated_amount || "");
        })
        .catch(() => {
          if (!cancelled) setEstimatedBTC("");
        })
        .finally(() => {
          if (!cancelled) setQuoteLoading(false);
        });
    }, 300);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [amount]);

  function handleAmountChange(val: string) {
    const cleaned = sanitizeDecimalInput(val, 2);
    setAmountInput(cleaned);
    setAmount(usdToCents(cleaned));
  }

  function openConfirm(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!address.trim()) {
      toast.error("Please fill in your Bitcoin destination address");
      return;
    }
    if (amount < MIN_WITHDRAW_CENTS) {
      toast.error(`Minimum withdrawal is ${formatUSD(MIN_WITHDRAW_CENTS)}`);
      return;
    }
    if (amount > balance) {
      toast.error("Insufficient balance");
      return;
    }
    setConfirmOpen(true);
  }

  async function doWithdraw() {
    setSubmitting(true);
    try {
      const res = await clientApi<Withdrawal>("/withdrawals", {
        method: "POST",
        body: JSON.stringify({
          amount,
          currency: "BTC",
          toAddress: address.trim(),
        }),
      });
      toast.success(
        res.status === "PROCESSING"
          ? "Withdrawal request submitted! Sign and broadcast the PSBT in your Zacrypt dashboard."
          : "Withdrawal processed",
      );
      const updated = await clientApi<{ balance: number }>("/wallet");
      setBalance(updated.balance);
      setHistory((prev) => [res, ...prev].slice(0, 50));
      setAddress("");
      setConfirmOpen(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Withdrawal failed");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Withdraw Balance</CardTitle>
        </CardHeader>
        <CardContent>
          <form onSubmit={openConfirm} className="space-y-4">
            <div className="rounded-lg bg-muted p-3 text-sm">
              Available balance:{" "}
              <span className="font-bold text-primary">
                {formatUSD(balance)}
              </span>
            </div>

            <div className="space-y-1.5">
              <Label>Amount (USD)</Label>
              <div className="relative">
                <span className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-sm font-semibold text-primary">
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
                  className="pl-7 pr-14"
                />
                <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs font-semibold text-muted-foreground">
                  USD
                </span>
              </div>
              <p className="text-xs text-muted-foreground">
                {quoteLoading ? (
                  "Calculating live BTC payout..."
                ) : estimatedBTC ? (
                  <>
                    Estimated payout:{" "}
                    <span className="font-mono font-semibold text-foreground">
                      ≈ {estimatedBTC} BTC
                    </span>
                  </>
                ) : (
                  "Converted to BTC at live Zacrypt rate."
                )}
              </p>
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="address">Bitcoin address</Label>
              <Input
                id="address"
                value={address}
                onChange={(e) => setAddress(e.target.value)}
                placeholder="Your BTC wallet address"
                maxLength={200}
              />
            </div>

            <Button type="submit" className="w-full" disabled={submitting}>
              {submitting ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" /> Processing...
                </>
              ) : (
                <>
                  <Send className="h-4 w-4" /> Withdraw
                </>
              )}
            </Button>
            <p className="text-xs text-muted-foreground">
              Balance is held once the withdrawal request is submitted. Network
              fees are handled in Zacrypt.
            </p>
          </form>
        </CardContent>
      </Card>

      <Dialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>Confirm withdrawal</DialogTitle>
            <DialogDescription>
              Review the withdrawal details before submitting.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2 rounded-lg border p-4 text-sm">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Withdraw</span>
              <span className="font-semibold">{formatUSD(amount)}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Estimated payout</span>
              <span className="font-mono font-semibold text-primary">
                {estimatedBTC ? `≈ ${estimatedBTC} BTC` : "Live BTC rate"}
              </span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">
                TipChain platform fee
              </span>
              <span className="text-xs font-medium text-emerald-600">
                None (handled by Zacrypt)
              </span>
            </div>
            <div className="border-t pt-2">
              <p className="text-xs text-muted-foreground">To address</p>
              <code className="mt-0.5 block break-all text-xs font-semibold">
                {address.trim()}
              </code>
            </div>
          </div>
          <DialogFooter className="gap-2 sm:justify-end">
            <Button
              type="button"
              variant="outline"
              onClick={() => setConfirmOpen(false)}
              disabled={submitting}
            >
              Cancel
            </Button>
            <Button
              type="button"
              onClick={doWithdraw}
              disabled={submitting}
            >
              {submitting ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" /> Processing...
                </>
              ) : (
                <>
                  <Send className="h-4 w-4" /> Confirm
                </>
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">Withdrawal History</CardTitle>
        </CardHeader>
        <CardContent>
          {history.length === 0 ? (
            <p className="py-8 text-center text-sm text-muted-foreground">
              No withdrawals yet.
            </p>
          ) : (
            <ul className="space-y-3">
              {history.map((w) => (
                <li
                  key={w.id}
                  className="rounded-lg border p-3 text-sm"
                >
                  <div className="flex items-center justify-between">
                    <span className="font-semibold">
                      {formatUSD(w.amount)}
                    </span>
                    <Badge variant={statusVariant[w.status] ?? "secondary"}>
                      {w.status}
                    </Badge>
                  </div>
                  <div className="mt-1 flex items-center gap-1 text-xs text-muted-foreground">
                    <code className="break-all">{w.toAddress}</code>
                    {w.cryptoAmount && (
                      <span className="shrink-0">
                        ({w.cryptoAmount} {w.currency})
                      </span>
                    )}
                  </div>
                  {w.txUrl && (
                    <a
                      href={w.txUrl}
                      target="_blank"
                      rel="noreferrer"
                      className="mt-1 inline-flex items-center gap-1 text-xs text-primary hover:underline"
                    >
                      <Copy className="h-3 w-3" /> View transaction
                    </a>
                  )}
                  {w.errorMessage && (
                    <p className="mt-1 text-xs text-destructive">
                      {w.errorMessage}
                    </p>
                  )}
                  <p className="mt-1 text-xs text-muted-foreground">
                    {w.createdAt}
                  </p>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
