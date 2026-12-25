"use client";

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { clientApi } from "@/lib/api";
import { usdToCents, formatUSD, formatUSDValue, sanitizeDecimalInput } from "@/lib/format";
import type { StreamSetting } from "@/types";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Copy, RefreshCw, MonitorPlay, ClipboardCheck, Send } from "lucide-react";

export default function TipChainPage() {
  const [setting, setSetting] = useState<StreamSetting | null>(null);
  const [minInput, setMinInput] = useState("");
  const [tierInputs, setTierInputs] = useState<string[]>([]);
  const [copied, setCopied] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testOpen, setTestOpen] = useState(false);

  const widgetUrl = setting?.streamKey
    ? `${window.location.origin}/widgets/mediashare?streamKey=${setting.streamKey}`
    : "";

  const demoUrl = setting?.streamKey
    ? `${window.location.origin}/widgets/mediashare?streamKey=${setting.streamKey}&demo=1`
    : "";

  const load = useCallback(async () => {
    try {
      const s = await clientApi<StreamSetting>("/stream-settings");
      const normalizedMin = Math.max(s.minimumDonation || 100, 100);
      setSetting({ ...s, minimumDonation: normalizedMin });
      setMinInput(formatUSDValue(normalizedMin));
      setTierInputs(
        (s.donationTiers || []).map((t) => formatUSDValue(t.amount || 100)),
      );
    } catch {
      toast.error("Failed to load data");
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  async function copyUrl() {
    try {
      await navigator.clipboard.writeText(widgetUrl);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("Failed to copy URL");
    }
  }

  async function regenerateKey() {
    if (!confirm("A new stream key will invalidate the old widget URL. Continue?")) return;
    try {
      const res = await clientApi<{ streamKey: string }>("/stream-settings/regenerate-key", {
        method: "POST",
      });
      setSetting((s) => (s ? { ...s, streamKey: res.streamKey } : s));
      toast.success("Stream key regenerated");
    } catch {
      toast.error("Failed to regenerate stream key");
    }
  }

  async function sendTest() {
    try {
      await clientApi("/media/test", { method: "POST" });
      toast.success("Demo media sent! Check the widget in ~2 seconds.");
    } catch {
      toast.error("Failed to send demo media");
    }
  }

  async function saveSettings() {
    if (!setting) return;
    setSaving(true);
    try {
      const updated = await clientApi<StreamSetting>("/stream-settings", {
        method: "PATCH",
        body: JSON.stringify({
          minimumDonation: setting.minimumDonation,
          defaultDuration: setting.defaultDuration,
          donationTiers: setting.donationTiers || [],
          youtubeEnabled: setting.youtubeEnabled,
          tiktokEnabled: setting.tiktokEnabled,
          gifEnabled: setting.gifEnabled,
          imageEnabled: setting.imageEnabled,
          showDonorName: setting.showDonorName,
          showMessage: setting.showMessage,
          showAmount: setting.showAmount,
        }),
      });
      setSetting(updated);
      toast.success("Settings saved");
    } catch {
      toast.error("Failed to save settings");
    } finally {
      setSaving(false);
    }
  }

  if (!setting) {
    return <Skeleton className="h-64 w-full" />;
  }

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-bold">Media Share</h1>
        <p className="text-muted-foreground">
          Open this widget in a browser, TV, or browser source.
        </p>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <MonitorPlay className="h-4 w-4" /> Widget URL
            <Badge variant="success">Active</Badge>
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          <code className="block break-all rounded-lg bg-muted p-3 text-xs">
            {widgetUrl}
          </code>
          <div className="flex flex-wrap gap-2">
            <Button onClick={copyUrl} variant="outline" size="sm">
              {copied ? (
                <>
                  <ClipboardCheck className="h-4 w-4" /> Copied
                </>
              ) : (
                <>
                  <Copy className="h-4 w-4" /> Copy URL
                </>
              )}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setTestOpen(true)}
            >
              <MonitorPlay className="h-4 w-4" /> Test Widget
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={sendTest}
            >
              <Send className="h-4 w-4" /> Test Donation
            </Button>
            <Button onClick={regenerateKey} variant="outline" size="sm">
              <RefreshCw className="h-4 w-4" /> Regenerate Key
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">Display Settings</CardTitle>
        </CardHeader>
        <CardContent className="space-y-5">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label>Minimum Donation (USD)</Label>
              <Input
                type="text"
                inputMode="decimal"
                value={minInput}
                onChange={(e) => {
                  const val = sanitizeDecimalInput(e.target.value, 2);
                  setMinInput(val);
                  setSetting({
                    ...setting,
                    minimumDonation: usdToCents(val),
                  });
                }}
                onBlur={() => {
                  const clamped = Math.max(setting.minimumDonation, 100);
                  setSetting({ ...setting, minimumDonation: clamped });
                  setMinInput(formatUSDValue(clamped));
                }}
                placeholder="1.00"
              />
              <p className="text-xs text-muted-foreground">
                Currently {formatUSD(setting.minimumDonation)}
              </p>
            </div>
            <div className="space-y-1.5">
              <Label>Display Duration per $1 USD (seconds)</Label>
              <Input
                type="number"
                min={3}
                value={setting.defaultDuration}
                onChange={(e) =>
                  setSetting({ ...setting, defaultDuration: Number(e.target.value) })
                }
              />
              {(() => {
                const sec =
                  setting.defaultDuration > 0 ? setting.defaultDuration : 10;
                return (
                  <p className="text-xs text-muted-foreground">
                    Auto-multiplies by donation amount: $1 = {Math.min(3600, sec)}s · $5 = {Math.min(3600, sec * 5)}s · $25 = {Math.min(3600, sec * 25)}s (overridden only if Duration Tiers are set).
                  </p>
                );
              })()}
            </div>
          </div>

          <div className="space-y-4 pt-2">
            <div className="flex items-center justify-between">
              <Label>Duration Tiers (max 5)</Label>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  const current = setting.donationTiers || [];
                  if (current.length < 5) {
                    setSetting({
                      ...setting,
                      donationTiers: [...current, { amount: 100, duration: 10 }],
                    });
                    setTierInputs((prev) => [...prev, formatUSDValue(100)]);
                  }
                }}
                disabled={(setting.donationTiers?.length || 0) >= 5}
              >
                Add Tier
              </Button>
            </div>
            {(setting.donationTiers || []).map((tier, index) => (
              <div key={index} className="flex items-center gap-2">
                <div className="flex-1 space-y-1.5">
                  <Label className="text-xs">Amount (USD)</Label>
                  <Input
                    type="text"
                    inputMode="decimal"
                    value={tierInputs[index] ?? formatUSDValue(tier.amount)}
                    onChange={(e) => {
                      const val = sanitizeDecimalInput(e.target.value, 2);
                      setTierInputs((prev) => {
                        const next = [...prev];
                        next[index] = val;
                        return next;
                      });
                      const newTiers = [...(setting.donationTiers || [])];
                      newTiers[index] = { ...tier, amount: usdToCents(val) };
                      setSetting({ ...setting, donationTiers: newTiers });
                    }}
                    onBlur={() => {
                      const clamped = Math.max(tier.amount, 100);
                      const newTiers = [...(setting.donationTiers || [])];
                      newTiers[index] = { ...tier, amount: clamped };
                      setSetting({ ...setting, donationTiers: newTiers });
                      setTierInputs((prev) => {
                        const next = [...prev];
                        next[index] = formatUSDValue(clamped);
                        return next;
                      });
                    }}
                  />
                  <p className="text-[10px] text-muted-foreground">{formatUSD(tier.amount)}</p>
                </div>
                <div className="flex-1 space-y-1.5">
                  <Label className="text-xs">Duration (seconds)</Label>
                  <Input
                    type="number"
                    min={3}
                    value={tier.duration}
                    onChange={(e) => {
                      const newTiers = [...(setting.donationTiers || [])];
                      newTiers[index] = { ...tier, duration: Number(e.target.value) };
                      setSetting({ ...setting, donationTiers: newTiers });
                    }}
                  />
                  <p className="text-[10px] text-transparent hidden sm:block">spacer</p>
                </div>
                <Button
                  variant="destructive"
                  size="icon"
                  className="mt-2"
                  onClick={() => {
                    const newTiers = [...(setting.donationTiers || [])];
                    newTiers.splice(index, 1);
                    setSetting({ ...setting, donationTiers: newTiers });
                    setTierInputs((prev) => {
                      const next = [...prev];
                      next.splice(index, 1);
                      return next;
                    });
                  }}
                >
                  <span className="sr-only">Remove</span>
                  &times;
                </Button>
              </div>
            ))}
          </div>

          {[
            { key: "youtubeEnabled", label: "Enable YouTube" },
            { key: "tiktokEnabled", label: "Enable TikTok" },
            { key: "gifEnabled", label: "Enable GIF" },
            { key: "imageEnabled", label: "Enable Image" },
            { key: "showDonorName", label: "Show Donor Name" },
            { key: "showAmount", label: "Show Amount" },
            { key: "showMessage", label: "Show Message" },
          ].map((item) => (
            <div
              key={item.key}
              className="flex items-center justify-between rounded-lg border p-3"
            >
              <Label>{item.label}</Label>
              <Switch
                checked={Boolean(setting[item.key as keyof StreamSetting])}
                onCheckedChange={(v) =>
                  setSetting({ ...setting, [item.key]: v })
                }
              />
            </div>
          ))}

          <Button onClick={saveSettings} disabled={saving}>
            {saving ? "Saving..." : "Save Settings"}
          </Button>
        </CardContent>
      </Card>

      {/* Preview widget (demo tm.mp4) */}
      <Dialog open={testOpen} onOpenChange={setTestOpen}>
        <DialogContent className="max-w-4xl">
          <DialogHeader>
            <DialogTitle>Widget Preview</DialogTitle>
          </DialogHeader>
          <div className="aspect-video w-full overflow-hidden rounded-lg border bg-black">
            {demoUrl ? (
              <iframe
                src={demoUrl}
                className="h-full w-full"
                title="Widget preview"
              />
            ) : (
              <div className="flex h-full items-center justify-center text-muted-foreground">
                No widget yet
              </div>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
