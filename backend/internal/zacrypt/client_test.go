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
	"testing"
	"time"
)

func TestSatsFormatting(t *testing.T) {
	if got := SatsToBTCString(1000); got != "0.00001000" {
		t.Fatalf("expected 0.00001000, got %s", got)
	}
	if got := SatsToBTCString(5000); got != "0.00005000" {
		t.Fatalf("expected 0.00005000, got %s", got)
	}
	if got := SatsToBTCString(125_000_000); got != "1.25000000" {
		t.Fatalf("expected 1.25000000, got %s", got)
	}
}

func TestCreateInvoiceWhiteLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/invoices" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-API-Key") != "pk_test_123" || r.Header.Get("X-API-Secret") != "sk_test_456" {
			t.Fatalf("missing auth headers")
		}
		if r.Header.Get("Idempotency-Key") != "DON-123" {
			t.Fatalf("unexpected idempotency key: %q", r.Header.Get("Idempotency-Key"))
		}

		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["mode"] != "whitelabel" || body["white_label"] != true {
			t.Fatalf("expected white-label mode in payload: %+v", body)
		}
		if body["amount"] != "0.00005000" {
			t.Fatalf("expected amount 0.00005000, got %v", body["amount"])
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":            "inv_abc",
			"status":        "pending",
			"btc_amount":    "0.00005000",
			"remaining_btc": "0.00005000",
			"btc_address":   "tb1qexampleaddress000000000000000000000",
			"expires_at":    "2026-12-31T00:00:00Z",
			"qr":            "bitcoin:tb1qexampleaddress000000000000000000000?amount=0.00005000",
		})
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)
	inv, err := c.CreateInvoice(context.Background(), CreateInvoiceParams{
		OrderNumber: "DON-123",
		AmountSats:  5000,
		Description: "Support creator",
	})
	if err != nil {
		t.Fatalf("CreateInvoice error: %v", err)
	}
	if inv.TxnID != "inv_abc" || inv.WalletHash != "tb1qexampleaddress000000000000000000000" {
		t.Fatalf("unexpected invoice fields: %+v", inv)
	}
	if !strings.HasPrefix(inv.QRCode, "data:image/png;base64,") {
		t.Fatalf("expected PNG data URI QR code, got %q", inv.QRCode)
	}
}

func TestGetOperation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/invoices/inv_abc" || r.URL.RawQuery != "mode=whitelabel" {
			t.Fatalf("unexpected path/query: %s", r.URL.String())
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "CONFIRMED",
			"btc_amount":    "0.00005000",
			"remaining_btc": "0.00000000",
			"received_btc":  "0.00005000",
			"confirmed_btc": "0.00005000",
			"overpaid_btc":  "0.00000000",
		})
	}))
	defer srv.Close()

	c := New("pk_test_123", "sk_test_456", "", srv.URL)
	op, err := c.GetOperation(context.Background(), "inv_abc")
	if err != nil {
		t.Fatalf("GetOperation error: %v", err)
	}
	if op.Status != "confirmed" || op.ReceivedAmount != "0.00005000" {
		t.Fatalf("unexpected operation: %+v", op)
	}
}

func TestRequestWithdrawal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/withdrawals" && r.Header.Get("X-API-Key") == "bad_key" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "insufficient funds"})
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
	if err != nil {
		t.Fatalf("RequestWithdrawal error: %v", err)
	}
	if res.ID != "wd_123" || res.Status != "pending_signature" || res.Amount != "0.00005000" {
		t.Fatalf("unexpected withdrawal result: %+v", res)
	}

	badClient := New("bad_key", "sk_test_456", "", srv.URL)
	_, err = badClient.RequestWithdrawal(context.Background(), "tb1qdest00000000000000000000000000000000", 5000, 0)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected *APIError 400, got %v", err)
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
