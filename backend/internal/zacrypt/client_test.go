package zacrypt

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFormattingHelpers(t *testing.T) {
	if got := SatsToBTCString(1000); got != "0.00001000" {
		t.Fatalf("expected 0.00001000, got %s", got)
	}
	if got := SatsToBTCString(125_000_000); got != "1.25000000" {
		t.Fatalf("expected 1.25000000, got %s", got)
	}
	if got := USDCentsToString(100); got != "1.00" {
		t.Fatalf("expected 1.00, got %s", got)
	}
	if got := USDCentsToString(2550); got != "25.50" {
		t.Fatalf("expected 25.50, got %s", got)
	}
}

func boolPtr(v bool) *bool { return &v }

func sampleCurrenciesPayload(amountUSD string) map[string]any {
	list := []map[string]any{
		{
			"code":                  "BTC",
			"currency":              "BTC",
			"symbol":                "BTC",
			"chain":                 "bitcoin",
			"asset":                 "BTC",
			"name":                  "Bitcoin",
			"decimals":              8,
			"enabled":               true,
			"white_label_supported": true,
			"price_usd":             "50000.00",
			"price_usd_numeric":     50000.0,
		},
		{
			"code":                  "SOL",
			"currency":              "SOL",
			"symbol":                "SOL",
			"chain":                 "solana",
			"asset":                 "SOL",
			"name":                  "Solana",
			"decimals":              9,
			"enabled":               true,
			"white_label_supported": true,
			"price_usd":             "100.00",
			"price_usd_numeric":     100.0,
		},
		{
			"code":                  "USDC_SOL",
			"currency":              "USDC",
			"symbol":                "USDC",
			"chain":                 "solana",
			"asset":                 "USDC",
			"name":                  "USD Coin (Solana)",
			"decimals":              6,
			"enabled":               true,
			"white_label_supported": true,
			"price_usd":             "1.00",
			"price_usd_numeric":     1.0,
		},
		{
			"code":                  "USDT_SOL",
			"currency":              "USDT",
			"symbol":                "USDT",
			"chain":                 "solana",
			"asset":                 "USDT",
			"name":                  "Tether USD (Solana)",
			"decimals":              6,
			"enabled":               true,
			"white_label_supported": true,
			"price_usd":             "1.00",
			"price_usd_numeric":     1.0,
		},
	}
	if amountUSD != "" {
		list[0]["estimated_amount"] = "0.00002000"
		list[0]["estimated_units"] = 2000
		list[0]["meets_minimum"] = true
		list[0]["quote_available"] = true
		list[1]["estimated_amount"] = "0.010000000"
		list[1]["estimated_units"] = 10_000_000
		list[1]["meets_minimum"] = true
		list[1]["quote_available"] = true
		list[2]["estimated_amount"] = "1.00"
		list[2]["estimated_units"] = 1_000_000
		list[2]["meets_minimum"] = true
		list[2]["quote_available"] = true
		list[3]["estimated_amount"] = "1.00"
		list[3]["estimated_units"] = 1_000_000
		list[3]["meets_minimum"] = true
		list[3]["quote_available"] = true
	}
	return map[string]any{"currencies": list}
}

func TestFetchCurrenciesAndCaching(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-API-Key") != "pk_test_123" || r.Header.Get("X-API-Secret") != "sk_test_456" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "unauthorized", "message": "Invalid API key"},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sampleCurrenciesPayload(r.URL.Query().Get("amount_usd")))
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)
	coins, err := c.FetchCurrencies(context.Background())
	if err != nil {
		t.Fatalf("FetchCurrencies error: %v", err)
	}
	if len(coins) != 4 {
		t.Fatalf("expected 4 currencies, got %d", len(coins))
	}
	if coins[2].Code != "USDC_SOL" || coins[2].Icon != "/crypto-icons/USDC_SOL.svg" {
		t.Fatalf("unexpected USDC_SOL normalization: %+v", coins[2])
	}
	if coins[3].Code != "USDT_SOL" || coins[3].Icon != "/crypto-icons/USDT_SOL.svg" {
		t.Fatalf("unexpected USDT_SOL normalization: %+v", coins[3])
	}

	// Second call should hit cache.
	if _, err := c.FetchCurrencies(context.Background()); err != nil {
		t.Fatalf("cached FetchCurrencies error: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call due to cache, got %d", hits.Load())
	}

	usdCoins, err := c.FetchCurrenciesForUSD(context.Background(), "1.00")
	if err != nil {
		t.Fatalf("FetchCurrenciesForUSD error: %v", err)
	}
	if usdCoins[0].EstimatedAmount != "0.00002000" || usdCoins[0].EstimatedUnits != 2000 {
		t.Fatalf("unexpected BTC USD quote: %+v", usdCoins[0])
	}
	if _, err := c.FetchCurrenciesForUSD(context.Background(), "1.00"); err != nil {
		t.Fatalf("cached FetchCurrenciesForUSD error: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream calls total, got %d", hits.Load())
	}

	// Error propagation + nested JSON error parsing.
	bad := New("bad", "bad", "", srv.URL)
	_, err = bad.FetchCurrencies(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Message != "Invalid API key" {
		t.Fatalf("expected nested 401 Invalid API key, got %v", err)
	}
}

func TestCreateInvoiceMultiChain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v1/currencies" {
			_ = json.NewEncoder(w).Encode(sampleCurrenciesPayload(""))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/invoices" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["mode"] != "whitelabel" || body["white_label"] != true {
			t.Fatalf("expected white-label mode: %+v", body)
		}
		if body["amount_usd"] != "5.00" {
			t.Fatalf("expected amount_usd 5.00, got %v", body["amount_usd"])
		}
		switch body["code"] {
		case "BTC":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            "inv_btc",
				"status":        "pending",
				"btc_amount":    "0.00010000",
				"remaining_btc": "0.00010000",
				"btc_address":   "bc1qexampleaddress000000000000000000000",
				"usd_amount":    "5.00",
				"usd_rate":      50000.0,
				"qr":            "bitcoin:bc1qexampleaddress000000000000000000000?amount=0.00010000",
			})
		case "SOL":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "inv_sol",
				"chain":             "solana",
				"asset":             "SOL",
				"status":            "pending",
				"amount":            "0.050000000",
				"receiving_address": "9Cr8imaw1Nb8s9KEzNTbhonPwhAVjdcVEJtaCTWqeSeV",
				"usd_amount":        "5.00",
				"usd_rate":          100.0,
				"qr":                "solana:9Cr8imaw1Nb8s9KEzNTbhonPwhAVjdcVEJtaCTWqeSeV?amount=0.050000000",
			})
		case "USDC_SOL":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "inv_usdc",
				"chain":             "solana",
				"asset":             "USDC",
				"status":            "pending",
				"amount":            "5.00",
				"receiving_address": "9Cr8imaw1Nb8s9KEzNTbhonPwhAVjdcVEJtaCTWqeSeV",
				"usd_amount":        "5.00",
				"usd_rate":          1.0,
			})
		case "USDT_SOL":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "inv_usdt",
				"chain":             "solana",
				"asset":             "USDT",
				"status":            "pending",
				"amount":            "5.00",
				"receiving_address": "9Cr8imaw1Nb8s9KEzNTbhonPwhAVjdcVEJtaCTWqeSeV",
				"usd_amount":        "5.00",
				"usd_rate":          1.0,
			})
		default:
			t.Fatalf("unexpected code: %v", body["code"])
		}
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)

	btcInv, err := c.CreateInvoice(context.Background(), CreateInvoiceParams{
		OrderNumber:    "DON-BTC",
		AmountUSDCents: 500,
		CurrencyCode:   "BTC",
		Description:    "Tip BTC",
	})
	if err != nil || btcInv.TxnID != "inv_btc" || btcInv.Chain != "bitcoin" || btcInv.Currency != "BTC" {
		t.Fatalf("unexpected BTC invoice: %+v err=%v", btcInv, err)
	}
	if !strings.HasPrefix(btcInv.QRCode, "data:image/png;base64,") {
		t.Fatalf("expected PNG QR data URI for BTC")
	}

	solInv, err := c.CreateInvoice(context.Background(), CreateInvoiceParams{
		OrderNumber:    "DON-SOL",
		AmountUSDCents: 500,
		CurrencyCode:   "SOL",
		Description:    "Tip SOL",
	})
	if err != nil || solInv.TxnID != "inv_sol" || solInv.Chain != "solana" || solInv.Currency != "SOL" || solInv.Amount != "0.050000000" {
		t.Fatalf("unexpected SOL invoice: %+v err=%v", solInv, err)
	}

	usdcInv, err := c.CreateInvoice(context.Background(), CreateInvoiceParams{
		OrderNumber:    "DON-USDC",
		AmountUSDCents: 500,
		CurrencyCode:   "USDC_SOL",
		Description:    "Tip USDC",
	})
	if err != nil || usdcInv.TxnID != "inv_usdc" || usdcInv.Chain != "solana" || usdcInv.Currency != "USDC" || usdcInv.Amount != "5.00" {
		t.Fatalf("unexpected USDC invoice: %+v err=%v", usdcInv, err)
	}

	usdtInv, err := c.CreateInvoice(context.Background(), CreateInvoiceParams{
		OrderNumber:    "DON-USDT",
		AmountUSDCents: 500,
		CurrencyCode:   "USDT_SOL",
		Description:    "Tip USDT",
	})
	if err != nil || usdtInv.TxnID != "inv_usdt" || usdtInv.Chain != "solana" || usdtInv.Currency != "USDT" || usdtInv.Amount != "5.00" {
		t.Fatalf("unexpected USDT invoice: %+v err=%v", usdtInv, err)
	}
}

func TestGetOperationBitcoinAndSolana(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/invoices/inv_btc":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":        "CONFIRMED",
				"btc_amount":    "0.00005000",
				"remaining_btc": "0.00000000",
				"received_btc":  "0.00005000",
				"confirmed_btc": "0.00005000",
			})
		case "/v1/invoices/inv_sol":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"chain":                 "solana",
				"asset":                 "SOL",
				"status":                "SETTLED",
				"expected_amount":       "0.050000000",
				"expected_amount_units": 50_000_000,
				"received_amount_units": 50_000_000,
				"decimals":              9,
				"receiving_address":     "9Cr8imaw1Nb8s9KEzNTbhonPwhAVjdcVEJtaCTWqeSeV",
				"usd_amount":            "5.00",
				"usd_rate":              100.0,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)
	btcOp, err := c.GetOperation(context.Background(), "inv_btc")
	if err != nil || btcOp.Status != "confirmed" || btcOp.Currency != "BTC" || btcOp.Chain != "bitcoin" {
		t.Fatalf("unexpected BTC operation: %+v err=%v", btcOp, err)
	}

	solOp, err := c.GetOperation(context.Background(), "inv_sol")
	if err != nil || solOp.Status != "settled" || solOp.Currency != "SOL" || solOp.Chain != "solana" || solOp.ReceivedAmount != "0.050000000" || solOp.PendingAmount != "0.000000000" {
		t.Fatalf("unexpected SOL operation: %+v err=%v", solOp, err)
	}
}

func TestRequestWithdrawalAndNestedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/withdrawals" && r.Header.Get("X-API-Key") == "bad_key" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "insufficient_funds", "message": "insufficient funds"},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"withdrawal": map[string]any{
				"public_id":          "wd_123",
				"status":             "pending_signature",
				"amount_sats":        5000,
				"estimated_fee_sats": 150,
			},
			"non_custodial_notice": "Sign PSBT in Zacrypt dashboard",
		})
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)
	res, err := c.RequestWithdrawal(context.Background(), "tb1qdest00000000000000000000000000000000", 5000, 0)
	if err != nil || res.ID != "wd_123" || res.Status != "pending_signature" || res.Amount != "0.00005000" {
		t.Fatalf("unexpected withdrawal result: %+v err=%v", res, err)
	}

	badClient := New("bad_key", "sk_test_456", "", srv.URL)
	_, err = badClient.RequestWithdrawal(context.Background(), "tb1qdest00000000000000000000000000000000", 5000, 0)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Message != "insufficient funds" {
		t.Fatalf("expected *APIError 400 insufficient funds, got %v", err)
	}
}

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "whsec_super_secret"
	c := New("pk_test_123", "sk_test_456", secret, "http://localhost:3000")
	payload := []byte(`{"id":"evt_1","type":"invoice.confirmed","data":{"invoice_id":"inv_1","external_id":"DON-1","status":"confirmed"}}`)
	now := time.Unix(1700000000, 0)

	sign := func(ts int64, body []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(fmt.Sprintf("%d.", ts)))
		mac.Write(body)
		return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
	}

	if !c.VerifyWebhookSignature(sign(now.Unix(), payload), payload, now) {
		t.Fatal("expected valid signature to verify")
	}
	if c.VerifyWebhookSignature(sign(now.Unix(), []byte(`{"tampered":true}`)), payload, now) {
		t.Fatal("expected tampered payload to fail")
	}
	if c.VerifyWebhookSignature(sign(now.Add(-10*time.Minute).Unix(), payload), payload, now) {
		t.Fatal("expected stale timestamp to fail replay protection")
	}
	if c.VerifyWebhookSignature("", payload, now) {
		t.Fatal("expected missing signature header to fail")
	}
}
