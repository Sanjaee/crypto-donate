"use client";

import { useEffect, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import Link from "next/link";
import { toast } from "sonner";
import { publicApi } from "@/lib/api";
import { btcToSats, formatBTC, formatBTCValue } from "@/lib/format";
import type { PublicProfile } from "@/types";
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
import { Loader2 } from "lucide-react";

const MIN_SATS = 30000;
const QUICK_AMOUNTS = [30000, 60000, 150000, 300000];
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
  const [amount, setAmount] = useState(MIN_SATS);
  const [amountInput, setAmountInput] = useState(formatBTCValue(MIN_SATS));
  const [mediaType, setMediaType] = useState("");
  const [message, setMessage] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const MAX_MESSAGE = 500;

  useEffect(() => {
    publicApi<PublicProfile>(`/users/${username}`)
      .then((p) => {
        setProfile(p);
        const minAmt = Math.max(p.minimumDonation || MIN_SATS, MIN_SATS);
        setAmount(minAmt);
        setAmountInput(formatBTCValue(minAmt));
      })
      .catch(() => setNotFound(true));
  }, [username]);

  const minRequired = Math.max(profile?.minimumDonation || MIN_SATS, MIN_SATS);

  function selectQuickAmount(sats: number) {
    setAmount(sats);
    setAmountInput(formatBTCValue(sats));
  }

  function handleAmountChange(val: string) {
    if (!/^[0-9]*[.,]?[0-9]{0,8}$/.test(val)) return;
    setAmountInput(val);
    setAmount(btcToSats(val));
  }

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!profile) return;
    if (amount < minRequired) {
      toast.error(`Minimum amount is ${formatBTC(minRequired)}`);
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
          currency: "BTC",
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
        <div className="flex flex-1 items-center justify-center">
          <Card className="max-w-sm">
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

  if (!profile) {
    return (
      <div className="flex min-h-screen flex-col">
        <div className="flex flex-1 items-center justify-center">
          <p className="text-muted-foreground">Loading...</p>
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
              Minimum {formatBTC(minRequired)}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={onSubmit} className="space-y-5">
              <div>
                <Label>Amount (BTC)</Label>
                <div className="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {QUICK_AMOUNTS.map((a) => (
                    <Button
                      key={a}
                      type="button"
                      variant={amount === a ? "default" : "outline"}
                      onClick={() => selectQuickAmount(a)}
                      className="text-xs sm:text-sm"
                    >
                      {formatBTCValue(a)}
                    </Button>
                  ))}
                </div>
                <div className="mt-2">
                  <div className="relative">
                    <span className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-lg font-semibold text-[#F7931A]">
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
                      placeholder="0.00030000"
                      className="pl-8 pr-14 text-left text-lg font-semibold"
                    />
                    <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs font-semibold text-muted-foreground">
                      BTC
                    </span>
                  </div>
                </div>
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
                disabled={submitting}
              >
                {submitting ? (
                  <>
                    <Loader2 className="h-4 w-4 animate-spin" /> Creating
                    invoice...
                  </>
                ) : (
                  `Pay ${formatBTC(amount)}`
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
