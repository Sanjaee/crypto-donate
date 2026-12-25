export type User = {
  id: string;
  email: string;
  username: string;
  name: string;
  avatarUrl?: string;
  role: string;
  createdAt: string;
};

export type Donation = {
  id: string;
  userId: string;
  donorName: string;
  amount: number;
  cryptoAmount?: string;
  currency?: string;
  message?: string;
  mediaType?: string;
  mediaUrl?: string;
  status: string;
  paymentStatus: string;
  platformFee: number;
  netAmount: number;
  createdAt: string;
  paidAt?: string | null;
};

export type WalletTransaction = {
  id: string;
  type: string;
  amount: number;
  balanceBefore: number;
  balanceAfter: number;
  referenceType?: string;
  description?: string;
  createdAt: string;
};

export type WalletSummary = {
  balance: number;
  pending: number;
  totalReceived: number;
  currency: string;
};

export type MediaItem = {
  id: string;
  donationId: string;
  mediaType: string;
  mediaUrl: string;
  status: string;
  duration: number;
  createdAt: string;
};

export type StreamSetting = {
  id: string;
  userId: string;
  streamKey: string;
  minimumDonation: number;
  defaultDuration: number;
  youtubeEnabled: boolean;
  tiktokEnabled: boolean;
  gifEnabled: boolean;
  imageEnabled: boolean;
  showDonorName: boolean;
  showMessage: boolean;
  showAmount: boolean;
  qrBgColor?: string;
  qrColor?: string;
  donationTiers?: { amount: number; duration: number }[];
};

export type PublicProfile = {
  username: string;
  name: string;
  avatarUrl?: string;
  minimumDonation: number;
  defaultDuration?: number;
};

export type WidgetConfig = {
  showDonorName: boolean;
  showMessage: boolean;
  showAmount: boolean;
  minimumDonation: number;
};

export type WidgetMedia = {
  id: string;
  donorName: string;
  amount: number;
  cryptoAmount?: string;
  currency?: string;
  message: string;
  mediaType: string;
  mediaUrl: string;
  duration: number;
};

export type CryptoCurrency = {
  code: string;
  cid: string;
  currency: string;
  symbol?: string;
  chain?: string;
  network?: string;
  asset?: string;
  name: string;
  decimals?: number;
  min_amount?: string;
  token_mint?: string;
  icon?: string;
  price_usd?: string;
  price_usd_numeric?: number;
  change_24h_pct?: number;
  enabled: boolean;
  white_label_supported?: boolean;
  estimated_amount?: string;
  estimated_units?: number;
  quote_amount_usd?: string;
  min_amount_usd?: string;
  meets_minimum?: boolean;
  quote_available?: boolean;
};

export type Withdrawal = {
  id: string;
  amount: number;
  platformFee: number;
  netAmount: number;
  currency: string;
  cryptoAmount?: string;
  toAddress: string;
  status: string;
  txUrl?: string;
  errorMessage?: string;
  createdAt: string;
};
