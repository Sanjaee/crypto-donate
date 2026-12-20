package payments

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"mediashare/backend/internal/logger"
	"mediashare/backend/internal/models"
	"mediashare/backend/internal/realtime"
	"mediashare/backend/internal/util"
	"mediashare/backend/internal/zacrypt"
)

type Handler struct {
	DB      *gorm.DB
	Zacrypt *zacrypt.Client
	Hub     *realtime.Hub
}

// settlementInfo carries the verified settlement payload.
type settlementInfo struct {
	OrderID       string
	TransactionID string // Zacrypt invoice_id
	PaymentType   string // BTC
	CryptoAmount  string // BTC amount paid
	Raw           any
}

// Currencies GET /payments/currencies — returns pure BTC white-label checkout method.
func (h *Handler) Currencies(c *gin.Context) {
	if !zacrypt.IsConfigured(h.Zacrypt) {
		logger.From(c).Warn("zacrypt not configured; currencies empty")
		util.OK(c, []any{})
		return
	}
	cs := h.Zacrypt.GetCurrencies()
	out := make([]map[string]any, 0, len(cs))
	for _, cur := range cs {
		if cur.Hidden == 1 || cur.Maintenance {
			continue
		}
		code := cur.Currency
		if code == "" {
			code = cur.Cid
		}
		out = append(out, map[string]any{
			"cid":      cur.Cid,
			"currency": cur.Currency,
			"name":     cur.Name,
			"icon":     "/crypto-icons/" + code + ".svg",
		})
	}
	util.OK(c, out)
}

func isOperationFullyPaid(op *zacrypt.Operation) bool {
	if op == nil {
		return false
	}
	expAmt, err1 := strconv.ParseFloat(op.Amount, 64)
	recAmt, err2 := strconv.ParseFloat(op.ReceivedAmount, 64)
	pendAmt, _ := strconv.ParseFloat(op.PendingAmount, 64)
	return err1 == nil && err2 == nil && expAmt > 0 && recAmt >= expAmt && pendAmt <= 0
}

// Status GET /payments/:orderId/status — public payment status & live Zacrypt reconciliation.
func (h *Handler) Status(c *gin.Context) {
	orderID := c.Param("orderId")

	var payment models.PaymentTransaction
	if err := h.DB.Where("order_id = ?", orderID).First(&payment).Error; err != nil {
		util.NotFound(c, "transaction not found")
		return
	}

	var gatewayStatus, pendingAmount, receivedAmount, overpaidAmount string

	// Reconcile pending payments directly against Zacrypt white-label API.
	if payment.Status == models.PaymentStatusPending &&
		payment.TransactionID != nil &&
		*payment.TransactionID != "" &&
		zacrypt.IsConfigured(h.Zacrypt) {
		op, err := h.Zacrypt.GetOperation(c.Request.Context(), *payment.TransactionID)
		if err != nil {
			logger.From(c).Warn("payment.reconcile_error",
				"order_id", orderID,
				"txn_id", *payment.TransactionID,
				"error", err.Error(),
			)
		} else if op != nil {
			gatewayStatus = op.Status
			pendingAmount = op.PendingAmount
			receivedAmount = op.ReceivedAmount
			overpaidAmount = op.OverpaidAmount
			logger.From(c).Info("payment.reconcile",
				"order_id", orderID,
				"txn_id", *payment.TransactionID,
				"gateway_status", op.Status,
				"amount", op.Amount,
				"currency", op.Currency,
			)
			switch op.Status {
			case "detected", "confirming", "confirmed", "overpaid":
				if isOperationFullyPaid(op) {
					paidAmt := op.ReceivedAmount
					if paidAmt == "" {
						paidAmt = op.Amount
					}
					info := settlementInfo{
						OrderID:       orderID,
						TransactionID: *payment.TransactionID,
						PaymentType:   "BTC",
						CryptoAmount:  paidAmt,
						Raw: map[string]any{
							"status":          op.Status,
							"order_number":    orderID,
							"txn_id":          *payment.TransactionID,
							"amount":          op.Amount,
							"received_amount": op.ReceivedAmount,
							"pending_amount":  op.PendingAmount,
							"overpaid_amount": op.OverpaidAmount,
							"wallet_hash":     op.DepositAddress,
							"currency":        "BTC",
						},
					}
					if err := h.settle(payment, info); err != nil {
						logger.From(c).Error("payment.reconcile_error", "order_id", orderID, "error", err)
					}
					h.DB.Where("order_id = ?", orderID).First(&payment)
				} else {
					logger.From(c).Warn("payment.underpaid_settle_blocked",
						"order_id", orderID,
						"expected", op.Amount,
						"received", op.ReceivedAmount,
						"pending", op.PendingAmount,
					)
				}
			case "expired":
				_ = h.expire(payment, settlementInfo{OrderID: orderID, TransactionID: *payment.TransactionID, Raw: op})
				h.DB.Where("order_id = ?", orderID).First(&payment)
			case "failed", "cancelled":
				_ = h.cancel(payment, settlementInfo{OrderID: orderID, TransactionID: *payment.TransactionID, Raw: op})
				h.DB.Where("order_id = ?", orderID).First(&payment)
			}
		}
	}

	// Parse stored Zacrypt invoice metadata for QR / deposit address / amounts.
	var qrCode, walletHash, cryptoAmount, currency string
	var raw map[string]any
	if json.Unmarshal([]byte(payment.RawResponse), &raw) == nil {
		data, _ := raw["data"].(map[string]any)
		if data == nil {
			data = raw
		}
		qrCode = toString(data["qr_code"])
		walletHash = toString(data["wallet_hash"])
		if walletHash == "" {
			walletHash = toString(data["deposit_address"])
		}
		cryptoAmount = toString(data["amount"])
		currency = toString(data["currency"])
		if gatewayStatus == "" {
			gatewayStatus = toString(data["status"])
		}
		if pendingAmount == "" {
			pendingAmount = toString(data["pending_amount"])
		}
		if receivedAmount == "" {
			receivedAmount = toString(data["received_amount"])
		}
		if overpaidAmount == "" {
			overpaidAmount = toString(data["overpaid_amount"])
		}
	}
	if !strings.HasPrefix(qrCode, "data:image/") {
		if qrCode != "" {
			qrCode = zacrypt.QRDataURI(qrCode, 256)
		} else if walletHash != "" {
			qrCode = zacrypt.QRDataURI(walletHash, 256)
		}
	}
	if currency == "" {
		currency = payment.PaymentType
	}
	if currency == "" {
		currency = "BTC"
	}

	util.OK(c, gin.H{
		"orderId":        payment.OrderID,
		"status":         payment.Status,
		"gatewayStatus":  gatewayStatus,
		"currency":       currency,
		"cryptoAmount":   cryptoAmount,
		"pendingAmount":  pendingAmount,
		"receivedAmount": receivedAmount,
		"overpaidAmount": overpaidAmount,
		"walletHash":     walletHash,
		"qrCode":         qrCode,
		"grossAmount":    payment.GrossAmount,
	})
}

// DevBackfill reconciles historical PAID donations from Zacrypt.
func (h *Handler) DevBackfill(c *gin.Context) {
	if !zacrypt.IsConfigured(h.Zacrypt) {
		util.Error(c, http.StatusServiceUnavailable, "payment gateway is not configured")
		return
	}
	var payments []models.PaymentTransaction
	if err := h.DB.Where("status = ?", models.PaymentStatusPaid).Find(&payments).Error; err != nil {
		util.InternalError(c, "failed to load payments")
		return
	}
	updated := 0
	for _, p := range payments {
		if p.TransactionID == nil || *p.TransactionID == "" || strings.HasPrefix(*p.TransactionID, "MOCK-") || strings.HasPrefix(*p.TransactionID, "SIM-") {
			continue
		}
		op, err := h.Zacrypt.GetOperation(c.Request.Context(), *p.TransactionID)
		if err != nil || op == nil {
			logger.From(c).Warn("backfill.skip", "txn", *p.TransactionID, "error", err)
			continue
		}
		h.DB.Table("ms_payment_transactions").Where("id = ?", p.ID).Update("raw_response", mustJSON(op))
		if op.Currency != "" && op.Amount != "" {
			h.DB.Model(&models.Donation{}).Where("id = ?", p.DonationID).
				Updates(map[string]any{"crypto_amount": op.Amount, "currency": op.Currency})
			updated++
		}
		logger.From(c).Info("backfill.ok", "order", p.OrderID, "amount", op.Amount, "currency", op.Currency)
	}
	util.OK(c, gin.H{"updated": updated})
}

// WebhookCrypto handles signed HMAC-SHA256 webhook callbacks from Zacrypt
// and cross-checks live invoice state before modifying financial balances.
func (h *Handler) WebhookCrypto(c *gin.Context) {
	if h.Zacrypt == nil || !h.Zacrypt.HasWebhookSecret() {
		util.Error(c, http.StatusServiceUnavailable, "webhook secret not configured")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		util.BadRequest(c, "invalid callback")
		return
	}

	sigHeader := c.GetHeader("X-Zacrypt-Signature")
	if !h.Zacrypt.VerifyWebhookSignature(sigHeader, raw, time.Now()) {
		logger.From(c).Warn("payment.verification_failed", "reason", "invalid signature")
		util.Error(c, http.StatusUnauthorized, "invalid webhook signature")
		return
	}

	evt, err := zacrypt.ParseWebhookEvent(raw)
	if err != nil {
		logger.From(c).Warn("payment.webhook_parse_failed", "error", err)
		util.BadRequest(c, "invalid webhook payload")
		return
	}

	var payment models.PaymentTransaction
	if evt.Data.ExternalID != "" {
		err = h.DB.Where("order_id = ?", evt.Data.ExternalID).First(&payment).Error
	}
	if (evt.Data.ExternalID == "" || err != nil) && evt.Data.InvoiceID != "" {
		err = h.DB.Where("transaction_id = ?", evt.Data.InvoiceID).First(&payment).Error
	}
	if err != nil {
		logger.From(c).Warn("payment.unknown_order", "order_id", evt.Data.ExternalID, "invoice_id", evt.Data.InvoiceID)
		util.Error(c, http.StatusNotFound, "order not found")
		return
	}

	invoiceID := evt.Data.InvoiceID
	if invoiceID == "" && payment.TransactionID != nil {
		invoiceID = *payment.TransactionID
	}

	effectiveStatus := strings.ToLower(strings.TrimSpace(evt.Data.Status))
	paidBTC := evt.Data.BTCAmount
	if paidBTC == "" && evt.Data.ReceivedSats > 0 {
		paidBTC = zacrypt.SatsToBTCString(evt.Data.ReceivedSats)
	}
	rawPayload := any(evt)

	var verifiedOp *zacrypt.Operation
	if zacrypt.IsConfigured(h.Zacrypt) && invoiceID != "" {
		op, opErr := h.Zacrypt.GetOperation(c.Request.Context(), invoiceID)
		if opErr != nil {
			logger.From(c).Warn("payment.webhook_reconcile_failed", "order_id", payment.OrderID, "invoice_id", invoiceID, "error", opErr)
			util.Error(c, http.StatusBadGateway, "failed to verify invoice status")
			return
		}
		verifiedOp = op
		effectiveStatus = strings.ToLower(strings.TrimSpace(op.Status))
		if op.ReceivedAmount != "" {
			paidBTC = op.ReceivedAmount
		} else if op.Amount != "" {
			paidBTC = op.Amount
		}
		rawPayload = op
	}

	info := settlementInfo{
		OrderID:       payment.OrderID,
		TransactionID: invoiceID,
		PaymentType:   "BTC",
		CryptoAmount:  paidBTC,
		Raw:           rawPayload,
	}

	switch effectiveStatus {
	case "detected", "confirming", "confirmed", "overpaid":
		if verifiedOp != nil {
			if !isOperationFullyPaid(verifiedOp) {
				logger.From(c).Warn("payment.webhook_underpaid_blocked", "order_id", payment.OrderID, "pending", verifiedOp.PendingAmount)
				util.OK(c, gin.H{"status": "ignored", "reason": "underpaid"})
				return
			}
		} else if evt.Data.RemainingSats > 0 || (evt.Data.RequiredSats > 0 && evt.Data.ReceivedSats < evt.Data.RequiredSats) {
			logger.From(c).Warn("payment.webhook_underpaid_blocked", "order_id", payment.OrderID, "remaining_sats", evt.Data.RemainingSats)
			util.OK(c, gin.H{"status": "ignored", "reason": "underpaid"})
			return
		}
		err = h.settle(payment, info)
	case "expired":
		err = h.expire(payment, info)
	case "failed", "cancelled":
		err = h.cancel(payment, info)
	default:
		// pending / detected / confirming / underpaid / late_payment — not finalized yet.
		logger.From(c).Info("payment.pending_update", "order_id", payment.OrderID, "status", effectiveStatus)
		util.OK(c, gin.H{"status": "ok", "gatewayStatus": effectiveStatus})
		return
	}

	if err != nil {
		logger.From(c).Error("payment.webhook_error", "order_id", payment.OrderID, "error", err)
		util.InternalError(c, "internal error")
		return
	}

	logger.From(c).Info("payment.webhook", "order_id", payment.OrderID, "status", effectiveStatus)
	util.OK(c, gin.H{"status": "ok"})
}

// settle menandai payment/donation PAID, kredit wallet (ledger),
// dan meng-queue media. Seluruhnya atomik.
func (h *Handler) settle(p models.PaymentTransaction, info settlementInfo) error {
	return h.DB.Transaction(func(tx *gorm.DB) error {
		var pay models.PaymentTransaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", p.ID).First(&pay).Error; err != nil {
			return err
		}
		if pay.Status == models.PaymentStatusPaid {
			// Idempotency: webhook duplikat.
			slog.Warn("payment.duplicate", "order_number", info.OrderID)
			return nil
		}

		now := time.Now()
		txID := info.TransactionID
		if err := tx.Model(&pay).Updates(map[string]any{
			"status":         models.PaymentStatusPaid,
			"payment_type":   info.PaymentType,
			"transaction_id": &txID,
			"raw_response":   mustJSON(info.Raw),
			"paid_at":        &now,
		}).Error; err != nil {
			return err
		}

		var donation models.Donation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", pay.DonationID).First(&donation).Error; err != nil {
			return err
		}
		if donation.Status != models.DonationStatusPaid {
			donationUpdates := map[string]any{
				"status":         models.DonationStatusPaid,
				"payment_status": models.PaymentStatusPaid,
				"paid_at":        &now,
			}
			if info.CryptoAmount != "" {
				donationUpdates["crypto_amount"] = info.CryptoAmount
			}
			if info.PaymentType != "" {
				donationUpdates["currency"] = info.PaymentType
			}
			if err := tx.Model(&donation).Updates(donationUpdates).Error; err != nil {
				return err
			}
		}

		if err := h.creditWallet(tx, donation.UserID, donation.NetAmount, donation.ID, donation.DonorName); err != nil {
			return err
		}

		// Selalu buat MediaItem (termasuk donation tanpa media = hanya teks),
		// agar kartu donor tetap tampil di widget.
		media := &models.MediaItem{
			DonationID: donation.ID,
			UserID:     donation.UserID,
			MediaType:  donation.MediaType,
			MediaURL:   donation.MediaURL,
			Status:     models.MediaStatusQueued,
			Duration:   10,
		}
		var setting models.StreamSetting
		if err := tx.Where("user_id = ?", donation.UserID).First(&setting).Error; err == nil {
			if setting.DefaultDuration > 0 {
				media.Duration = setting.DefaultDuration
			}
			if donation.Amount >= 30000 {
				media.Duration = int((donation.Amount / 30000) * 100)
			}
			if len(setting.DonationTiers) > 0 && string(setting.DonationTiers) != "[]" && string(setting.DonationTiers) != "null" {
				var tiers []struct {
					Amount   int64 `json:"amount"`
					Duration int   `json:"duration"`
				}
				if err := json.Unmarshal(setting.DonationTiers, &tiers); err == nil {
					var bestDuration int
					var maxMatchedAmount int64 = -1
					for _, t := range tiers {
						if donation.Amount >= t.Amount && t.Amount > maxMatchedAmount {
							maxMatchedAmount = t.Amount
							bestDuration = t.Duration
						}
					}
					if bestDuration > 0 {
						media.Duration = bestDuration
					}
				}
			}
		}
		if err := tx.Create(media).Error; err != nil {
			return err
		}
		slog.Info("media.queued", "media_id", media.ID, "donation_id", donation.ID)

		// Notifikasi realtime ke widget yang terhubung.
		if h.Hub != nil {
			h.Hub.Notify(donation.UserID, []byte(`{"type":"media"}`))
		}

		slog.Info("payment.settled", "order_number", info.OrderID, "net", donation.NetAmount)
		return nil
	})
}

// creditWallet menambah balance dengan row lock + mencatat ledger.
func (h *Handler) creditWallet(tx *gorm.DB, userID uuid.UUID, amount int64, refID uuid.UUID, donorName string) error {
	var wallet models.Wallet
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ?", userID).First(&wallet).Error; err != nil {
		return err
	}

	before := wallet.Balance
	after := before + amount
	if err := tx.Model(&wallet).Update("balance", after).Error; err != nil {
		return err
	}

	desc := "Support from " + donorName
	ledger := &models.WalletTransaction{
		WalletID:      wallet.ID,
		Type:          models.LedgerCredit,
		Amount:        amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		ReferenceType: models.RefTypeDonation,
		ReferenceID:   refID,
		Description:   desc,
	}
	if err := tx.Create(ledger).Error; err != nil {
		return err
	}
	slog.Info("wallet.transaction", "wallet_id", wallet.ID, "amount", amount, "balance_after", after)
	return nil
}

func (h *Handler) expire(p models.PaymentTransaction, info settlementInfo) error {
	return h.updatePaymentStatus(p, models.PaymentStatusExpired, info)
}

func (h *Handler) cancel(p models.PaymentTransaction, info settlementInfo) error {
	return h.updatePaymentStatus(p, models.PaymentStatusCancelled, info)
}

func (h *Handler) updatePaymentStatus(p models.PaymentTransaction, status string, info settlementInfo) error {
	return h.DB.Transaction(func(tx *gorm.DB) error {
		var pay models.PaymentTransaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", p.ID).First(&pay).Error; err != nil {
			return err
		}
		if pay.Status == models.PaymentStatusPaid {
			// Jangan downgrade payment yang sudah PAID.
			return nil
		}
		now := time.Now()
		txID := info.TransactionID
		return tx.Model(&pay).Updates(map[string]any{
			"status":         status,
			"transaction_id": &txID,
			"raw_response":   mustJSON(info.Raw),
			"paid_at":        &now,
		}).Error
	})
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
