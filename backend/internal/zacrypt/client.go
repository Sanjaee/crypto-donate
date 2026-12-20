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
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	MinInvoiceSats = int64(1000)
	SatsPerBitcoin = int64(100_000_000)
	webhookMaxSkew = 5 * time.Minute
)

// ErrGatewayUnavailable is returned when Zacrypt API credentials are missing or placeholders.
var ErrGatewayUnavailable = errors.New("payment gateway is not configured")

// APIError represents a definitive HTTP error response from Zacrypt.
type APIError struct {
	StatusCode int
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

// Client interacts with the Zacrypt non-custodial white-label Bitcoin payment gateway.
type Client struct {
	APIKey        string
	APISecret     string
	WebhookSecret string
	BaseURL       string
	HTTPClient    *http.Client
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

// Currency describes a supported checkout currency (pure BTC white-label).
type Currency struct {
	Cid         string `json:"cid"`
	Currency    string `json:"currency"`
	Name        string `json:"name"`
	Hidden      int    `json:"hidden"`
	Maintenance bool   `json:"maintenance"`
}

// CreateInvoiceParams contains inputs to create a Zacrypt white-label BTC invoice.
type CreateInvoiceParams struct {
	OrderNumber string
	Description string
	AmountSats  int64
}

// Invoice holds the white-label invoice details returned to TipChain.
type Invoice struct {
	TxnID         string `json:"txn_id"`
	Amount        string `json:"amount"`
	PendingAmount string `json:"pending_amount"`
	WalletHash    string `json:"wallet_hash"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
	ExpiresAt     string `json:"expires_at"`
	BIP21URI      string `json:"bip21_uri"`
	QRCode        string `json:"qr_code"`
}

// Operation captures the live reconciliation state of a Zacrypt invoice.
type Operation struct {
	Status          string `json:"status"` // pending | detected | confirming | confirmed | underpaid | overpaid | expired | late_payment | failed
	Amount          string `json:"amount"`
	PendingAmount   string `json:"pending_amount"`
	ReceivedAmount  string `json:"received_amount"`
	ConfirmedAmount string `json:"confirmed_amount,omitempty"`
	OverpaidAmount  string `json:"overpaid_amount,omitempty"`
	Currency        string `json:"currency"`
	DepositAddress  string `json:"deposit_address,omitempty"`
	QRCode          string `json:"qr_code,omitempty"`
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
		Status        string `json:"status"`
		BTCAmount     string `json:"btc_amount"`
		RequiredSats  int64  `json:"required_sats"`
		ReceivedSats  int64  `json:"received_sats"`
		ConfirmedSats int64  `json:"confirmed_sats"`
		RemainingSats int64  `json:"remaining_sats"`
		OverpaidSats  int64  `json:"overpaid_sats"`
	} `json:"data"`
}

// GetCurrencies returns Bitcoin as the single white-label currency.
func (c *Client) GetCurrencies() []Currency {
	return []Currency{
		{
			Cid:      "BTC",
			Currency: "BTC",
			Name:     "Bitcoin",
		},
	}
}

// CreateInvoice requests a pure white-label Bitcoin invoice via POST /v1/invoices.
func (c *Client) CreateInvoice(ctx context.Context, p CreateInvoiceParams) (*Invoice, error) {
	if !IsConfigured(c) {
		return nil, ErrGatewayUnavailable
	}
	sats := p.AmountSats
	if sats < MinInvoiceSats {
		sats = MinInvoiceSats
	}
	btcAmount := SatsToBTCString(sats)

	payload := map[string]any{
		"external_id": p.OrderNumber,
		"amount":      btcAmount,
		"mode":        "whitelabel",
		"white_label": true,
		"description": p.Description,
	}

	body, err := c.doJSON(ctx, http.MethodPost, "/v1/invoices", payload, p.OrderNumber)
	if err != nil {
		return nil, err
	}

	var resp struct {
		ID           string `json:"id"`
		PublicID     string `json:"public_id"`
		Status       string `json:"status"`
		BTCAmount    string `json:"btc_amount"`
		RemainingBTC string `json:"remaining_btc"`
		BTCAddress   string `json:"btc_address"`
		DepositAddr  string `json:"deposit_address"`
		ExpiresAt    string `json:"expires_at"`
		QR           string `json:"qr"`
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
		amt = btcAmount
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

	return &Invoice{
		TxnID:         invID,
		Amount:        amt,
		PendingAmount: rem,
		WalletHash:    addr,
		Currency:      "BTC",
		Status:        status,
		ExpiresAt:     resp.ExpiresAt,
		BIP21URI:      bip21,
		QRCode:        QRDataURI(bip21, 256),
	}, nil
}

// GetOperation fetches the live state of a Zacrypt white-label invoice.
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
		Status         string `json:"status"`
		BTCAmount      string `json:"btc_amount"`
		RemainingBTC   string `json:"remaining_btc"`
		ReceivedBTC    string `json:"received_btc"`
		ConfirmedBTC   string `json:"confirmed_btc"`
		OverpaidBTC    string `json:"overpaid_btc"`
		DepositAddress string `json:"deposit_address"`
		QR             string `json:"qr"`
	}
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, errors.New("zacrypt operation: unexpected response")
	}
	if rec.Status == "" {
		return nil, errors.New("zacrypt operation: missing status")
	}

	return &Operation{
		Status:          strings.ToLower(rec.Status),
		Amount:          rec.BTCAmount,
		PendingAmount:   rec.RemainingBTC,
		ReceivedAmount:  rec.ReceivedBTC,
		ConfirmedAmount: rec.ConfirmedBTC,
		OverpaidAmount:  rec.OverpaidBTC,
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
		return nil, &APIError{StatusCode: http.StatusBadRequest, Message: "withdrawal amount below minimum 1000 sats"}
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
		return body, &APIError{
			StatusCode: resp.StatusCode,
			Message:    gatewayErrorMessage(body),
		}
	}
	return body, nil
}

func gatewayErrorMessage(body []byte) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil {
		if e.Message != "" {
			return e.Message
		}
		if e.Error != "" {
			return e.Error
		}
	}
	return "unknown error"
}
