package zacrypt

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MinInvoiceSats = int64(1000)
	SatsPerBitcoin = int64(100_000_000)
	webhookMaxSkew = 5 * time.Minute
	currencyTTL    = 5 * time.Second
	maxUSDCacheLen = 128
)

// ErrGatewayUnavailable is returned when Zacrypt API credentials are missing or placeholders.
var ErrGatewayUnavailable = errors.New("payment gateway is not configured")

// APIError represents a definitive HTTP error response from Zacrypt.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("zacrypt api %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("zacrypt api status %d", e.StatusCode)
}

type cachedCurrencyEntry struct {
	coins  []Currency
	expiry time.Time
}

// Client interacts with the Zacrypt non-custodial white-label multi-chain payment gateway.
type Client struct {
	APIKey        string
	APISecret     string
	WebhookSecret string
	BaseURL       string
	HTTPClient    *http.Client

	mu                sync.Mutex
	cachedCoins       []Currency
	cachedCoinsExpiry time.Time
	usdCache          map[string]cachedCurrencyEntry
}

// New creates a Zacrypt API client with a bounded HTTP timeout.
func New(apiKey, apiSecret, webhookSecret, baseURL string) *Client {
	return &Client{
		APIKey:        strings.TrimSpace(apiKey),
		APISecret:     strings.TrimSpace(apiSecret),
		WebhookSecret: strings.TrimSpace(webhookSecret),
		BaseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient:    &http.Client{Timeout: 20 * time.Second},
	}
}

// IsConfigured reports whether real Zacrypt API credentials and base URL are present.
func IsConfigured(c *Client) bool {
	return c != nil &&
		c.BaseURL != "" &&
		c.APIKey != "" && c.APIKey != "CHANGE_ME" &&
		c.APISecret != "" && c.APISecret != "CHANGE_ME"
}

// HasWebhookSecret reports whether HMAC webhook verification is configured.
func (c *Client) HasWebhookSecret() bool {
	return c != nil && c.WebhookSecret != "" && c.WebhookSecret != "CHANGE_ME"
}

// SatsToBTCString formats integer satoshis as an exact 8-decimal BTC string.
func SatsToBTCString(sats int64) string {
	if sats < 0 {
		sats = 0
	}
	return fmt.Sprintf("%d.%08d", sats/SatsPerBitcoin, sats%SatsPerBitcoin)
}

// USDCentsToString formats integer USD cents as an exact 2-decimal USD string (e.g. 100 -> "1.00").
func USDCentsToString(cents int64) string {
	if cents < 0 {
		cents = 0
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func formatBaseUnits(units int64, decimals int) string {
	if decimals <= 0 {
		return strconv.FormatInt(units, 10)
	}
	neg := units < 0
	if neg {
		units = -units
	}
	scale := int64(math.Pow10(decimals))
	whole := units / scale
	frac := units % scale
	out := fmt.Sprintf("%d.%0*d", whole, decimals, frac)
	if neg {
		return "-" + out
	}
	return out
}

// Currency describes a supported white-label currency returned by Zacrypt GET /v1/currencies.
type Currency struct {
	Code                string  `json:"code,omitempty"`
	Cid                 string  `json:"cid"`
	Currency            string  `json:"currency"`
	Symbol              string  `json:"symbol,omitempty"`
	Chain               string  `json:"chain,omitempty"`
	Network             string  `json:"network,omitempty"`
	Asset               string  `json:"asset,omitempty"`
	Name                string  `json:"name"`
	Decimals            int     `json:"decimals,omitempty"`
	MinAmount           string  `json:"min_amount,omitempty"`
	TokenMint           string  `json:"token_mint,omitempty"`
	Icon                string  `json:"icon,omitempty"`
	PriceUsd            string  `json:"price_usd,omitempty"`
	PriceUsdNumeric     float64 `json:"price_usd_numeric,omitempty"`
	Change24hPct        float64 `json:"change_24h_pct,omitempty"`
	Enabled             bool    `json:"enabled"`
	WhiteLabelSupported bool    `json:"white_label_supported,omitempty"`
	EstimatedAmount     string  `json:"estimated_amount,omitempty"`
	EstimatedUnits      int64   `json:"estimated_units,omitempty"`
	QuoteAmountUSD      string  `json:"quote_amount_usd,omitempty"`
	MinAmountUSD        string  `json:"min_amount_usd,omitempty"`
	MeetsMinimum        *bool   `json:"meets_minimum,omitempty"`
	QuoteAvailable      *bool   `json:"quote_available,omitempty"`
	Hidden              int     `json:"hidden,omitempty"`
	Maintenance         bool    `json:"maintenance,omitempty"`
}

// CreateInvoiceParams contains inputs to create a Zacrypt white-label invoice.
type CreateInvoiceParams struct {
	OrderNumber    string
	Description    string
	AmountUSDCents int64
	AmountSats     int64 // Legacy fallback when AmountUSDCents <= 0.
	CurrencyCode   string
}

// Invoice holds the white-label invoice details returned to TipChain.
type Invoice struct {
	TxnID         string  `json:"txn_id"`
	Chain         string  `json:"chain,omitempty"`
	Code          string  `json:"code,omitempty"`
	Amount        string  `json:"amount"`
	PendingAmount string  `json:"pending_amount"`
	WalletHash    string  `json:"wallet_hash"`
	Currency      string  `json:"currency"`
	USDAmount     string  `json:"usd_amount,omitempty"`
	USDRate       float64 `json:"usd_rate,omitempty"`
	Status        string  `json:"status"`
	ExpiresAt     string  `json:"expires_at"`
	BIP21URI      string  `json:"bip21_uri"`
	QRCode        string  `json:"qr_code"`
}

// Operation captures the live reconciliation state of a Zacrypt invoice.
type Operation struct {
	Chain           string  `json:"chain,omitempty"`
	Status          string  `json:"status"` // pending | detected | confirming | confirmed | settled | underpaid | overpaid | expired | late_payment | failed
	Amount          string  `json:"amount"`
	PendingAmount   string  `json:"pending_amount"`
	ReceivedAmount  string  `json:"received_amount"`
	ConfirmedAmount string  `json:"confirmed_amount,omitempty"`
	OverpaidAmount  string  `json:"overpaid_amount,omitempty"`
	USDAmount       string  `json:"usd_amount,omitempty"`
	USDRate         float64 `json:"usd_rate,omitempty"`
	Currency        string  `json:"currency"`
	DepositAddress  string  `json:"deposit_address,omitempty"`
	QRCode          string  `json:"qr_code,omitempty"`
}

// WithdrawResult captures the response of POST /v1/withdrawals (non-custodial PSBT).
type WithdrawResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Amount string `json:"amount"`
	Fee    string `json:"fee"`
	TxID   string `json:"txid,omitempty"`
	TxURL  string `json:"tx_url,omitempty"`
	Notice string `json:"notice,omitempty"`
}

// WebhookEvent models the signed webhook envelope sent by Zacrypt.
type WebhookEvent struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Network   string `json:"network"`
	CreatedAt string `json:"created_at"`
	Data      struct {
		InvoiceID     string `json:"invoice_id"`
		ExternalID    string `json:"external_id"`
		Chain         string `json:"chain"`
		Asset         string `json:"asset"`
		Status        string `json:"status"`
		BTCAmount     string `json:"btc_amount"`
		RequiredSats  int64  `json:"required_sats"`
		ReceivedSats  int64  `json:"received_sats"`
		ConfirmedSats int64  `json:"confirmed_sats"`
		RemainingSats int64  `json:"remaining_sats"`
		OverpaidSats  int64  `json:"overpaid_sats"`
	} `json:"data"`
}

// FetchCurrencies loads supported white-label currencies and live USD prices
// strictly from Zacrypt's authenticated GET /v1/currencies endpoint.
// Errors are never masked with hardcoded fallback coins.
func (c *Client) FetchCurrencies(ctx context.Context) ([]Currency, error) {
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}

	c.mu.Lock()
	if time.Now().Before(c.cachedCoinsExpiry) && len(c.cachedCoins) > 0 {
		out := make([]Currency, len(c.cachedCoins))
		copy(out, c.cachedCoins)
		c.mu.Unlock()
		return out, nil
	}
	c.mu.Unlock()

	body, err := c.doJSON(ctx, http.MethodGet, "/v1/currencies", nil, "")
	if err != nil {
		return nil, err
	}

	normalized, err := parseCurrenciesResponse(body)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.cachedCoins = make([]Currency, len(normalized))
	copy(c.cachedCoins, normalized)
	c.cachedCoinsExpiry = time.Now().Add(currencyTTL)
	c.mu.Unlock()

	return normalized, nil
}

// FetchCurrenciesForUSD fetches live supported currencies calculated server-side
// by Zacrypt for the requested USD amount (via GET /v1/currencies?amount_usd=...).
// Successful responses are cached in a bounded map (max 128 keys) for 5 seconds.
func (c *Client) FetchCurrenciesForUSD(ctx context.Context, amountUSD string) ([]Currency, error) {
	trimmed := strings.TrimSpace(amountUSD)
	if trimmed == "" {
		return c.FetchCurrencies(ctx)
	}
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}

	now := time.Now()
	c.mu.Lock()
	if entry, ok := c.usdCache[trimmed]; ok && now.Before(entry.expiry) && len(entry.coins) > 0 {
		out := make([]Currency, len(entry.coins))
		copy(out, entry.coins)
		c.mu.Unlock()
		return out, nil
	}
	c.mu.Unlock()

	body, err := c.doJSON(ctx, http.MethodGet, "/v1/currencies?amount_usd="+url.QueryEscape(trimmed), nil, "")
	if err != nil {
		return nil, err
	}
	normalized, err := parseCurrenciesResponse(body)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.usdCache == nil {
		c.usdCache = make(map[string]cachedCurrencyEntry)
	} else if len(c.usdCache) >= maxUSDCacheLen {
		for k, v := range c.usdCache {
			if !now.Before(v.expiry) {
				delete(c.usdCache, k)
			}
		}
		if len(c.usdCache) >= maxUSDCacheLen {
			c.usdCache = make(map[string]cachedCurrencyEntry)
		}
	}
	cp := make([]Currency, len(normalized))
	copy(cp, normalized)
	c.usdCache[trimmed] = cachedCurrencyEntry{
		coins:  cp,
		expiry: time.Now().Add(currencyTTL),
	}
	c.mu.Unlock()

	return normalized, nil
}

func parseCurrenciesResponse(body []byte) ([]Currency, error) {
	var raw struct {
		Currencies []json.RawMessage `json:"currencies"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errors.New("zacrypt currencies: malformed response")
	}
	if len(raw.Currencies) == 0 {
		return nil, errors.New("zacrypt currencies: no currencies returned")
	}

	normalized := make([]Currency, 0, len(raw.Currencies))
	for _, entry := range raw.Currencies {
		var c Currency
		// Default Enabled to true if omitted by upstream.
		c.Enabled = true
		if err := json.Unmarshal(entry, &c); err != nil {
			continue
		}
		if strings.TrimSpace(c.Currency) == "" {
			c.Currency = strings.TrimSpace(c.Symbol)
		}
		if strings.TrimSpace(c.Currency) == "" {
			c.Currency = strings.TrimSpace(c.Cid)
		}
		if strings.TrimSpace(c.Currency) == "" {
			continue
		}
		c.Currency = strings.ToUpper(strings.TrimSpace(c.Currency))
		if strings.TrimSpace(c.Symbol) == "" {
			c.Symbol = c.Currency
		} else {
			c.Symbol = strings.ToUpper(strings.TrimSpace(c.Symbol))
		}
		if strings.TrimSpace(c.Asset) == "" {
			c.Asset = c.Currency
		} else {
			c.Asset = strings.ToUpper(strings.TrimSpace(c.Asset))
		}
		if strings.TrimSpace(c.Cid) == "" {
			c.Cid = c.Currency
		}
		if strings.TrimSpace(c.Code) == "" {
			if (c.Currency == "USDC" || c.Currency == "USDT") && strings.EqualFold(c.Chain, "solana") {
				c.Code = c.Currency + "_SOL"
			} else {
				c.Code = c.Currency
			}
		} else {
			c.Code = strings.ToUpper(strings.TrimSpace(c.Code))
		}
		if strings.TrimSpace(c.Chain) == "" {
			if c.Currency == "SOL" || c.Currency == "USDC" || c.Currency == "USDT" {
				c.Chain = "solana"
			} else if c.Currency == "HYPE" {
				c.Chain = "hyperevm"
			} else {
				c.Chain = "bitcoin"
			}
		} else {
			c.Chain = strings.ToLower(strings.TrimSpace(c.Chain))
		}
		if strings.TrimSpace(c.Icon) == "" {
			iconCode := c.Code
			if iconCode == "" {
				iconCode = c.Currency
			}
			c.Icon = "/crypto-icons/" + iconCode + ".svg"
		}
		if c.PriceUsdNumeric <= 0 && c.PriceUsd != "" {
			if parsed, pErr := strconv.ParseFloat(c.PriceUsd, 64); pErr == nil && parsed > 0 {
				c.PriceUsdNumeric = parsed
			}
		} else if c.PriceUsd == "" && c.PriceUsdNumeric > 0 {
			c.PriceUsd = fmt.Sprintf("%.2f", c.PriceUsdNumeric)
		}
		normalized = append(normalized, c)
	}
	if len(normalized) == 0 {
		return nil, errors.New("zacrypt currencies: no valid currencies returned")
	}
	return normalized, nil
}

// ResolveCurrency matches a requested coin code/currency/cid/symbol against the live
// gateway catalog returned by GET /v1/currencies.
func (c *Client) ResolveCurrency(ctx context.Context, requested string) (*Currency, []Currency, error) {
	coins, err := c.FetchCurrencies(ctx)
	if err != nil {
		return nil, nil, err
	}
	target := strings.ToUpper(strings.TrimSpace(requested))
	if target == "" {
		for i := range coins {
			if coins[i].Enabled && coins[i].Hidden != 1 && !coins[i].Maintenance {
				selected := coins[i]
				return &selected, coins, nil
			}
		}
		selected := coins[0]
		return &selected, coins, nil
	}
	for i := range coins {
		coin := coins[i]
		if !coin.Enabled || coin.Hidden == 1 || coin.Maintenance {
			continue
		}
		if strings.EqualFold(coin.Code, target) ||
			strings.EqualFold(coin.Currency, target) ||
			strings.EqualFold(coin.Cid, target) ||
			strings.EqualFold(coin.Symbol, target) {
			selected := coin
			return &selected, coins, nil
		}
	}
	if target == "USDC" || target == "USDC_SOL" {
		for i := range coins {
			coin := coins[i]
			if !coin.Enabled || coin.Hidden == 1 || coin.Maintenance {
				continue
			}
			if strings.EqualFold(coin.Currency, "USDC") || strings.EqualFold(coin.Code, "USDC_SOL") {
				selected := coin
				return &selected, coins, nil
			}
		}
	}
	if target == "USDT" || target == "USDT_SOL" {
		for i := range coins {
			coin := coins[i]
			if !coin.Enabled || coin.Hidden == 1 || coin.Maintenance {
				continue
			}
			if strings.EqualFold(coin.Currency, "USDT") || strings.EqualFold(coin.Code, "USDT_SOL") {
				selected := coin
				return &selected, coins, nil
			}
		}
	}
	return nil, coins, &APIError{
		StatusCode: http.StatusBadRequest,
		Code:       "unsupported_currency",
		Message:    "unsupported white-label currency: " + target,
	}
}

// CreateInvoice requests a pure white-label multi-chain invoice (BTC, SOL, USDC_SOL) via POST /v1/invoices.
func (c *Client) CreateInvoice(ctx context.Context, p CreateInvoiceParams) (*Invoice, error) {
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}

	selected, _, err := c.ResolveCurrency(ctx, p.CurrencyCode)
	if err != nil {
		return nil, err
	}

	selectedChain := strings.ToLower(strings.TrimSpace(selected.Chain))
	selectedAsset := strings.ToUpper(strings.TrimSpace(selected.Currency))
	if selectedChain == "" {
		if selectedAsset == "SOL" || selectedAsset == "USDC" || selectedAsset == "USDT" {
			selectedChain = "solana"
		} else if selectedAsset == "HYPE" {
			selectedChain = "hyperevm"
		} else {
			selectedChain = "bitcoin"
		}
	}
	coinCode := strings.ToUpper(strings.TrimSpace(selected.Code))
	if coinCode == "" {
		if (selectedAsset == "USDC" || selectedAsset == "USDT") && selectedChain == "solana" {
			coinCode = selectedAsset + "_SOL"
		} else {
			coinCode = selectedAsset
		}
	}

	payload := map[string]any{
		"external_id": p.OrderNumber,
		"code":        coinCode,
		"chain":       selectedChain,
		"asset":       selectedAsset,
		"mode":        "whitelabel",
		"white_label": true,
		"description": p.Description,
	}

	var fallbackBTC string
	if p.AmountUSDCents > 0 {
		payload["amount_usd"] = USDCentsToString(p.AmountUSDCents)
	} else if p.AmountSats > 0 && selectedChain == "bitcoin" {
		sats := p.AmountSats
		if sats < MinInvoiceSats {
			sats = MinInvoiceSats
		}
		fallbackBTC = SatsToBTCString(sats)
		payload["amount"] = fallbackBTC
	} else {
		return nil, &APIError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_amount",
			Message:    "invoice amount must be greater than zero",
		}
	}

	body, err := c.doJSON(ctx, http.MethodPost, "/v1/invoices", payload, p.OrderNumber)
	if err != nil {
		return nil, err
	}

	if selectedChain == "solana" || selectedChain == "hyperevm" {
		return parseSolanaInvoiceResponse(body, coinCode, selectedAsset, p.AmountUSDCents)
	}
	return parseBitcoinInvoiceResponse(body, coinCode, fallbackBTC, p.AmountUSDCents)
}

func parseBitcoinInvoiceResponse(body []byte, code, fallbackBTC string, amountUSDCents int64) (*Invoice, error) {
	var resp struct {
		ID           string  `json:"id"`
		PublicID     string  `json:"public_id"`
		Status       string  `json:"status"`
		BTCAmount    string  `json:"btc_amount"`
		RemainingBTC string  `json:"remaining_btc"`
		BTCAddress   string  `json:"btc_address"`
		DepositAddr  string  `json:"deposit_address"`
		ExpiresAt    string  `json:"expires_at"`
		QR           string  `json:"qr"`
		USDAmount    string  `json:"usd_amount"`
		USDRate      float64 `json:"usd_rate"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("zacrypt invoice: malformed response")
	}

	invID := resp.ID
	if invID == "" {
		invID = resp.PublicID
	}
	addr := resp.BTCAddress
	if addr == "" {
		addr = resp.DepositAddr
	}
	if invID == "" || addr == "" {
		return nil, errors.New("zacrypt invoice: white-label deposit address missing")
	}

	amt := resp.BTCAmount
	if amt == "" {
		amt = fallbackBTC
	}
	if amt == "" {
		return nil, errors.New("zacrypt invoice: calculated btc_amount missing")
	}
	rem := resp.RemainingBTC
	if rem == "" {
		rem = amt
	}
	bip21 := resp.QR
	if bip21 == "" {
		bip21 = fmt.Sprintf("bitcoin:%s?amount=%s", addr, amt)
	}
	status := strings.ToLower(resp.Status)
	if status == "" {
		status = "pending"
	}
	usdAmt := resp.USDAmount
	if usdAmt == "" && amountUSDCents > 0 {
		usdAmt = USDCentsToString(amountUSDCents)
	}

	return &Invoice{
		TxnID:         invID,
		Chain:         "bitcoin",
		Code:          code,
		Amount:        amt,
		PendingAmount: rem,
		WalletHash:    addr,
		Currency:      "BTC",
		USDAmount:     usdAmt,
		USDRate:       resp.USDRate,
		Status:        status,
		ExpiresAt:     resp.ExpiresAt,
		BIP21URI:      bip21,
		QRCode:        QRDataURI(bip21, 256),
	}, nil
}

func parseSolanaInvoiceResponse(body []byte, code, fallbackAsset string, amountUSDCents int64) (*Invoice, error) {
	var resp struct {
		ID               string  `json:"id"`
		PublicID         string  `json:"public_id"`
		Chain            string  `json:"chain"`
		Asset            string  `json:"asset"`
		Amount           string  `json:"amount"`
		ReceivingAddress string  `json:"receiving_address"`
		Status           string  `json:"status"`
		ExpiresAt        string  `json:"expires_at"`
		QR               string  `json:"qr"`
		USDAmount        string  `json:"usd_amount"`
		USDRate          float64 `json:"usd_rate"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("zacrypt solana invoice: malformed response")
	}

	invID := resp.ID
	if invID == "" {
		invID = resp.PublicID
	}
	if invID == "" || resp.ReceivingAddress == "" {
		return nil, errors.New("zacrypt solana invoice: receiving address missing")
	}
	amt := resp.Amount
	if amt == "" {
		return nil, errors.New("zacrypt solana invoice: calculated amount missing")
	}
	asset := strings.ToUpper(strings.TrimSpace(resp.Asset))
	if asset == "" {
		asset = fallbackAsset
	}
	chain := strings.ToLower(strings.TrimSpace(resp.Chain))
	if chain == "" {
		if asset == "HYPE" {
			chain = "hyperevm"
		} else {
			chain = "solana"
		}
	}
	qrURI := resp.QR
	if qrURI == "" {
		if chain == "hyperevm" {
			qrURI = fmt.Sprintf("ethereum:%s", resp.ReceivingAddress)
		} else {
			qrURI = fmt.Sprintf("solana:%s?amount=%s", resp.ReceivingAddress, amt)
		}
	}
	status := strings.ToLower(resp.Status)
	if status == "" {
		status = "pending"
	}
	usdAmt := resp.USDAmount
	if usdAmt == "" && amountUSDCents > 0 {
		usdAmt = USDCentsToString(amountUSDCents)
	}

	return &Invoice{
		TxnID:         invID,
		Chain:         chain,
		Code:          code,
		Amount:        amt,
		PendingAmount: amt,
		WalletHash:    resp.ReceivingAddress,
		Currency:      asset,
		USDAmount:     usdAmt,
		USDRate:       resp.USDRate,
		Status:        status,
		ExpiresAt:     resp.ExpiresAt,
		BIP21URI:      qrURI,
		QRCode:        QRDataURI(qrURI, 256),
	}, nil
}

// GetOperation fetches the live state of a Zacrypt white-label invoice (BTC, SOL, or USDC).
func (c *Client) GetOperation(ctx context.Context, invoiceID string) (*Operation, error) {
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}
	if invoiceID == "" || strings.HasPrefix(invoiceID, "MOCK-") || strings.HasPrefix(invoiceID, "SIM-") {
		return nil, errors.New("zacrypt operation: invalid invoice id")
	}

	path := "/v1/invoices/" + url.PathEscape(invoiceID) + "?mode=whitelabel"
	body, err := c.doJSON(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}

	var rec struct {
		Chain               string  `json:"chain"`
		Asset               string  `json:"asset"`
		Status              string  `json:"status"`
		BTCAmount           string  `json:"btc_amount"`
		RemainingBTC        string  `json:"remaining_btc"`
		ReceivedBTC         string  `json:"received_btc"`
		ConfirmedBTC        string  `json:"confirmed_btc"`
		OverpaidBTC         string  `json:"overpaid_btc"`
		DepositAddress      string  `json:"deposit_address"`
		ExpectedAmount      string  `json:"expected_amount"`
		ExpectedAmountUnits int64   `json:"expected_amount_units"`
		ReceivedAmountUnits int64   `json:"received_amount_units"`
		Decimals            int     `json:"decimals"`
		ReceivingAddress    string  `json:"receiving_address"`
		QR                  string  `json:"qr"`
		USDAmount           string  `json:"usd_amount"`
		USDRate             float64 `json:"usd_rate"`
	}
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, errors.New("zacrypt operation: unexpected response")
	}
	if rec.Status == "" {
		return nil, errors.New("zacrypt operation: missing status")
	}

	if strings.EqualFold(rec.Chain, "solana") || strings.EqualFold(rec.Chain, "hyperevm") || rec.ReceivingAddress != "" {
		dec := rec.Decimals
		if dec <= 0 {
			if strings.EqualFold(rec.Asset, "USDC") || strings.EqualFold(rec.Asset, "USDT") {
				dec = 6
			} else {
				dec = 9
			}
		}
		amt := rec.ExpectedAmount
		if amt == "" && rec.ExpectedAmountUnits > 0 {
			amt = formatBaseUnits(rec.ExpectedAmountUnits, dec)
		}
		remUnits := rec.ExpectedAmountUnits - rec.ReceivedAmountUnits
		if remUnits < 0 {
			remUnits = 0
		}
		overUnits := rec.ReceivedAmountUnits - rec.ExpectedAmountUnits
		if overUnits < 0 {
			overUnits = 0
		}
		asset := strings.ToUpper(strings.TrimSpace(rec.Asset))
		if asset == "" {
			asset = "SOL"
		}
		opChain := strings.ToLower(strings.TrimSpace(rec.Chain))
		if opChain == "" {
			opChain = "solana"
		}
		return &Operation{
			Chain:           opChain,
			Status:          strings.ToLower(rec.Status),
			Amount:          amt,
			PendingAmount:   formatBaseUnits(remUnits, dec),
			ReceivedAmount:  formatBaseUnits(rec.ReceivedAmountUnits, dec),
			ConfirmedAmount: formatBaseUnits(rec.ReceivedAmountUnits, dec),
			OverpaidAmount:  formatBaseUnits(overUnits, dec),
			USDAmount:       rec.USDAmount,
			USDRate:         rec.USDRate,
			Currency:        asset,
			DepositAddress:  rec.ReceivingAddress,
			QRCode:          rec.QR,
		}, nil
	}

	return &Operation{
		Chain:           "bitcoin",
		Status:          strings.ToLower(rec.Status),
		Amount:          rec.BTCAmount,
		PendingAmount:   rec.RemainingBTC,
		ReceivedAmount:  rec.ReceivedBTC,
		ConfirmedAmount: rec.ConfirmedBTC,
		OverpaidAmount:  rec.OverpaidBTC,
		USDAmount:       rec.USDAmount,
		USDRate:         rec.USDRate,
		Currency:        "BTC",
		DepositAddress:  rec.DepositAddress,
		QRCode:          rec.QR,
	}, nil
}

// RequestWithdrawal creates a non-custodial withdrawal PSBT request in Zacrypt
// via POST /v1/withdrawals. The withdrawal remains in pending_signature until
// the merchant explicitly signs and broadcasts it in the Zacrypt dashboard.
func (c *Client) RequestWithdrawal(ctx context.Context, toAddress string, amountSats, feeRateSatVB int64) (*WithdrawResult, error) {
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}
	if amountSats < MinInvoiceSats {
		return nil, &APIError{StatusCode: http.StatusBadRequest, Message: "withdrawal amount below minimum 0.00001000 BTC"}
	}

	payload := map[string]any{
		"destination_address": strings.TrimSpace(toAddress),
		"amount_sats":         amountSats,
	}
	if feeRateSatVB > 0 {
		payload["fee_rate_sat_vb"] = feeRateSatVB
	}

	body, err := c.doJSON(ctx, http.MethodPost, "/v1/withdrawals", payload, "")
	if err != nil {
		return nil, err
	}

	var resp struct {
		Withdrawal struct {
			ID               string `json:"id"`
			PublicID         string `json:"public_id"`
			Status           string `json:"status"`
			AmountSats       int64  `json:"amount_sats"`
			EstimatedFeeSats int64  `json:"estimated_fee_sats"`
			TxID             string `json:"txid"`
		} `json:"withdrawal"`
		Notice string `json:"non_custodial_notice"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("zacrypt withdrawal: unexpected response")
	}

	wID := resp.Withdrawal.PublicID
	if wID == "" {
		wID = resp.Withdrawal.ID
	}
	if wID == "" {
		return nil, errors.New("zacrypt withdrawal: missing withdrawal id")
	}

	status := strings.ToLower(resp.Withdrawal.Status)
	if status == "" {
		status = "pending_signature"
	}
	amtSats := resp.Withdrawal.AmountSats
	if amtSats <= 0 {
		amtSats = amountSats
	}
	feeStr := "0.00000000"
	if resp.Withdrawal.EstimatedFeeSats > 0 {
		feeStr = SatsToBTCString(resp.Withdrawal.EstimatedFeeSats)
	}

	return &WithdrawResult{
		ID:     wID,
		Status: status,
		Amount: SatsToBTCString(amtSats),
		Fee:    feeStr,
		TxID:   resp.Withdrawal.TxID,
		Notice: resp.Notice,
	}, nil
}

// VerifyWebhookSignature validates Zacrypt's X-Zacrypt-Signature header:
// "t=<unix>,v1=<hex_hmac_sha256>" over "<t>.<rawPayload>" within a 5-minute skew window.
func (c *Client) VerifyWebhookSignature(headerVal string, rawPayload []byte, now time.Time) bool {
	if !c.HasWebhookSecret() || headerVal == "" {
		return false
	}

	var ts int64
	var v1 string
	for _, part := range strings.Split(headerVal, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			if parsed, err := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64); err == nil {
				ts = parsed
			}
		case "v1":
			v1 = strings.TrimSpace(kv[1])
		}
	}
	if ts <= 0 || v1 == "" {
		return false
	}

	delta := now.Unix() - ts
	if delta < 0 {
		delta = -delta
	}
	if time.Duration(delta)*time.Second > webhookMaxSkew {
		return false
	}

	mac := hmac.New(sha256.New, []byte(c.WebhookSecret))
	mac.Write([]byte(fmt.Sprintf("%d.", ts)))
	mac.Write(rawPayload)
	expectedHex := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expectedHex), []byte(strings.ToLower(v1)))
}

// ParseWebhookEvent unmarshals a signed Zacrypt webhook JSON payload.
func ParseWebhookEvent(rawPayload []byte) (*WebhookEvent, error) {
	var evt WebhookEvent
	if err := json.Unmarshal(rawPayload, &evt); err != nil {
		return nil, errors.New("zacrypt webhook: invalid json payload")
	}
	if evt.Type == "" && evt.Data.InvoiceID == "" && evt.Data.ExternalID == "" {
		return nil, errors.New("zacrypt webhook: missing event fields")
	}
	return &evt, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, idempotencyKey string) ([]byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, errors.New("zacrypt: failed to encode request")
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return nil, errors.New("zacrypt: failed to build request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", c.APIKey)
	req.Header.Set("X-API-Secret", c.APISecret)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("zacrypt request failed: %v", ue.Err)
		}
		return nil, errors.New("zacrypt request failed")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, errors.New("zacrypt: failed to read response")
	}
	if resp.StatusCode >= 400 {
		slog.Warn("zacrypt gateway http error", "path", path, "status", resp.StatusCode)
		code, msg := gatewayErrorDetails(body)
		return body, &APIError{
			StatusCode: resp.StatusCode,
			Code:       code,
			Message:    msg,
		}
	}
	return body, nil
}

func gatewayErrorDetails(body []byte) (string, string) {
	// Nested Zacrypt format: {"error":{"code":"...","message":"..."}}
	var nested struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &nested) == nil && (nested.Error.Message != "" || nested.Error.Code != "") {
		msg := nested.Error.Message
		if msg == "" {
			msg = nested.Error.Code
		}
		return nested.Error.Code, msg
	}

	// Flat format: {"error":"...","message":"..."}
	var flat struct {
		Code    string `json:"code"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &flat) == nil {
		if flat.Message != "" {
			return flat.Code, flat.Message
		}
		if flat.Error != "" {
			return flat.Code, flat.Error
		}
	}
	return "", "unknown error"
}
