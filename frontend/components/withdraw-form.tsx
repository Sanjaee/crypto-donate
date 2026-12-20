"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import { clientApi } from "@/lib/api";
import { btcToSats, formatBTC, formatBTCValue } from "@/lib/format";
import type { Withdrawal } from "@/types";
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

const MIN_WITHDRAW = 1000;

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
  const [feePct, setFeePct] = useState(0);
  const [amount, setAmount] = useState(MIN_WITHDRAW);
  const [amountInput, setAmountInput] = useState(formatBTCValue(MIN_WITHDRAW));
  const [address, setAddress] = useState("");
  const [history, setHistory] = useState<Withdrawal[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);

  useEffect(() => {
    clientApi<{
      balance: number;
      platformFeePct?: number;
    }>("/wallet")
      .then((w) => {
        setBalance(w.balance);
        setFeePct(w.platformFeePct ?? 0);
      })
      .catch(() => {});
    clientApi<Withdrawal[]>("/withdrawals")
      .then((list) => setHistory(list))
      .catch(() => {});
  }, []);

  const platformFee = Math.floor((amount * feePct) / 100);
  const netAmount = Math.max(amount - platformFee, 0);

  function handleAmountChange(val: string) {
    if (!/^[0-9]*[.,]?[0-9]{0,8}$/.test(val)) return;
    setAmountInput(val);
    setAmount(btcToSats(val));
  }

  function openConfirm(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!address.trim()) {
      toast.error("Please fill in your Bitcoin destination address");
      return;
    }
    if (amount < MIN_WITHDRAW) {
      toast.error(`Minimum withdrawal is ${formatBTC(MIN_WITHDRAW)}`);
      return;
    }
    if (netAmount < MIN_WITHDRAW) {
      toast.error(
        `Net withdrawal after fee must be at least ${formatBTC(MIN_WITHDRAW)}`,
      );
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
          <CardTitle className="text-base">Withdraw Bitcoin</CardTitle>
        </CardHeader>
        <CardContent>
          <form onSubmit={openConfirm} className="space-y-4">
            <div className="rounded-lg bg-muted p-3 text-sm">
              Available balance:{" "}
              <span className="font-bold text-[#F7931A]">
                {formatBTC(balance)}
              </span>
            </div>

            <div className="space-y-1.5">
              <Label>Amount (BTC)</Label>
              <div className="relative">
                <span className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-sm font-semibold text-[#F7931A]">
                  ₿
                </span>
                <Input
                  type="text"
                  inputMode="decimal"
                  value={amountInput}
                  onChange={(e) => handleAmountChange(e.target.value)}
                  onBlur={() => {
                    if (amount > 0) setAmountInput(formatBTCValue(amount));
                  }}
                  placeholder="0.00001000"
                  className="pl-7 pr-14"
                />
                <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs font-semibold text-muted-foreground">
                  BTC
                </span>
              </div>
              <p className="text-xs text-muted-foreground">
                You receive {formatBTC(netAmount)} after {feePct}% platform fee.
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
              Platform fee ({feePct}%) is deducted from the amount. Balance is
              held once the withdrawal request is submitted.
            </p>
          </form>
        </CardContent>
      </Card>

      <Dialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>Confirm withdrawal</DialogTitle>
            <DialogDescription>
              Review the Bitcoin amounts before sending.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2 rounded-lg border p-4 text-sm">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Withdraw</span>
              <span className="font-semibold">{formatBTC(amount)}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">
                Platform fee ({feePct}%)
              </span>
              <span className="font-semibold text-destructive">
                -{formatBTC(platformFee)}
              </span>
            </div>
            <div className="flex items-center justify-between border-t pt-2">
              <span className="font-medium">You receive</span>
              <span className="font-bold text-primary">
                {formatBTC(netAmount)}
              </span>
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
                      {formatBTC(w.amount)}
                    </span>
                    <Badge variant={statusVariant[w.status] ?? "secondary"}>
                      {w.status}
                    </Badge>
                  </div>
                  <div className="mt-1 flex items-center gap-1 text-xs text-muted-foreground">
                    <code className="break-all">{w.toAddress}</code>
                    {w.cryptoAmount && (
                      <span className="shrink-0">
                        ({w.cryptoAmount} BTC)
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
