package donations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"mediashare/backend/internal/config"
	"mediashare/backend/internal/logger"
	"mediashare/backend/internal/models"
	"mediashare/backend/internal/util"
	"mediashare/backend/internal/zacrypt"
)

const minDonationCents = int64(100) // $1.00 USD

type Handler struct {
	DB      *gorm.DB
	Zacrypt *zacrypt.Client
	Config  *config.Config
}

type createDonationRequest struct {
	Username  string `json:"username" binding:"required"`
	DonorName string `json:"donorName" binding:"required"`
	Amount    int64  `json:"amount" binding:"required"` // integer USD cents
	Currency  string `json:"currency"`                  // Zacrypt code: BTC, SOL, USDC_SOL
	Message   string `json:"message"`
	MediaType string `json:"mediaType"`
	MediaURL  string `json:"mediaUrl"`
}

type createDonationResponse struct {
	DonationID   string `json:"donationId"`
	OrderID      string `json:"orderId"`
	TxnID        string `json:"txnId"`
	InvoiceURL   string `json:"invoiceUrl"`
	QRCode       string `json:"qrCode"`
	Chain        string `json:"chain,omitempty"`
	Currency     string `json:"currency"`
	CryptoAmount string `json:"cryptoAmount"`
	USDAmount    string `json:"usdAmount,omitempty"`
	WalletHash   string `json:"walletHash"`
	Amount       int64  `json:"amount"`
}

// Create creates a donation + white-label multi-chain invoice via Zacrypt (zero TipChain fee).
func (h *Handler) Create(c *gin.Context) {
	var req createDonationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		util.BadRequest(c, "invalid data")
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DonorName = strings.TrimSpace(req.DonorName)
	req.MediaType = strings.ToLower(strings.TrimSpace(req.MediaType))

	if len(req.DonorName) > 100 {
		util.BadRequest(c, "donor name is too long")
		return
	}
	if len(req.Message) > 500 {
		util.BadRequest(c, "message is too long")
		return
	}

	var user models.User
	if err := h.DB.Where("username = ?", req.Username).First(&user).Error; err != nil {
		util.NotFound(c, "user not found")
		return
	}

	var setting models.StreamSetting
	if err := h.DB.Where("user_id = ?", user.ID).First(&setting).Error; err != nil {
		util.NotFound(c, "stream setting not found")
		return
	}

	minDonation := setting.MinimumDonation
	if minDonation < minDonationCents {
		minDonation = minDonationCents
	}
	if req.Amount < minDonation {
		util.Error(c, http.StatusBadRequest, "minimum amount is "+util.FormatUSD(minDonation))
		return
	}

	if !zacrypt.IsConfigured(h.Zacrypt) {
		util.Error(c, http.StatusServiceUnavailable, "Payment provider is not configured yet")
		return
	}

	normalizedURL := ""
	if req.MediaType != "" {
		if !mediaTypeEnabled(setting, req.MediaType) {
			util.Error(c, http.StatusBadRequest, "media type not allowed")
			return
		}
		normalized, err := util.ValidateMediaURL(req.MediaType, req.MediaURL)
		if err != nil {
			util.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		normalizedURL = normalized
	}

	// Platform fees are handled non-custodially by Zacrypt — no TipChain fee deducted.
	platformFee := int64(0)
	gross := req.Amount

	donation := &models.Donation{
		UserID:        user.ID,
		DonorName:     req.DonorName,
		Amount:        req.Amount,
		Message:       req.Message,
		MediaType:     req.MediaType,
		MediaURL:      normalizedURL,
		Status:        models.DonationStatusPending,
		PaymentStatus: models.PaymentStatusPending,
		PlatformFee:   platformFee,
		NetAmount:     req.Amount,
	}
	if err := h.DB.Create(donation).Error; err != nil {
		util.InternalError(c, "failed to create donation")
		return
	}

	orderID := util.NextOrderID()

	payment := &models.PaymentTransaction{
		DonationID:  donation.ID,
		OrderID:     orderID,
		Provider:    "ZACRYPT",
		GrossAmount: gross,
		Status:      models.PaymentStatusPending,
	}
	if err := h.DB.Create(payment).Error; err != nil {
		util.InternalError(c, "failed to create payment")
		return
	}

	inv, err := h.createInvoice(c.Request.Context(), req, gross, orderID, user.Username)
	if err != nil {
		logger.From(c).Error("donation.create_invoice_error", "order_id", orderID, "error", err)
		h.DB.Model(payment).Update("raw_response", mustJSON(map[string]any{"error": err.Error()}))

		var apiErr *zacrypt.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			msg := apiErr.Message
			if msg == "" {
				msg = "invalid invoice request"
			}
			util.Error(c, http.StatusBadRequest, msg)
			return
		}
		// Return 503 (never 502) so Cloudflare preserves JSON error body.
		util.Error(c, http.StatusServiceUnavailable, "failed to create crypto invoice")
		return
	}

	if inv != nil {
		raw, _ := json.Marshal(inv)
		currency := orDefault(inv.Currency, "BTC")
		h.DB.Model(payment).Updates(map[string]any{
			"raw_response":   string(raw),
			"transaction_id": inv.TxnID,
			"payment_type":   currency,
		})
		h.DB.Model(donation).Updates(map[string]any{
			"currency":      currency,
			"crypto_amount": inv.Amount,
		})
	}

	usdAmt := inv.USDAmount
	if usdAmt == "" {
		usdAmt = util.USDCentsToString(gross)
	}

	util.OK(c, createDonationResponse{
		DonationID:   donation.ID.String(),
		OrderID:      orderID,
		TxnID:        inv.TxnID,
		InvoiceURL:   "",
		QRCode:       qrCodeForInvoice(inv),
		Chain:        inv.Chain,
		Currency:     orDefault(inv.Currency, "BTC"),
		CryptoAmount: inv.Amount,
		USDAmount:    usdAmt,
		WalletHash:   inv.WalletHash,
		Amount:       gross,
	})
}

// qrCodeForInvoice returns the PNG QR data URI for a Zacrypt white-label invoice.
func qrCodeForInvoice(inv *zacrypt.Invoice) string {
	if inv == nil {
		return ""
	}
	if strings.HasPrefix(inv.QRCode, "data:image/") {
		return inv.QRCode
	}
	if inv.BIP21URI != "" {
		if qr := zacrypt.QRDataURI(inv.BIP21URI, 256); qr != "" {
			return qr
		}
	}
	if inv.WalletHash != "" {
		return zacrypt.QRDataURI(inv.WalletHash, 256)
	}
	return ""
}

// createInvoice creates a Zacrypt pure white-label invoice from integer USD cents.
func (h *Handler) createInvoice(ctx context.Context, req createDonationRequest, grossCents int64, orderID, username string) (*zacrypt.Invoice, error) {
	if !zacrypt.IsConfigured(h.Zacrypt) {
		return nil, fmt.Errorf("payment provider is not configured")
	}

	desc := fmt.Sprintf("Support for %s", username)
	if msg := strings.TrimSpace(req.Message); msg != "" {
		desc = fmt.Sprintf("Support for %s: %s", username, msg)
	}

	return h.Zacrypt.CreateInvoice(ctx, zacrypt.CreateInvoiceParams{
		OrderNumber:    orderID,
		AmountUSDCents: grossCents,
		CurrencyCode:   strings.TrimSpace(req.Currency),
		Description:    desc,
	})
}

// List menampilkan donation milik user yang sedang login.
func (h *Handler) List(c *gin.Context) {
	userID, _ := c.Get("userID")
	id := userID.(uuid.UUID)

	var list []models.Donation
	if err := h.DB.Where("user_id = ?", id).Order("created_at DESC").Limit(50).Find(&list).Error; err != nil {
		util.InternalError(c, "failed to load data")
		return
	}
	util.OK(c, list)
}

// Get detail donation (ownership check).
func (h *Handler) Get(c *gin.Context) {
	userID, _ := c.Get("userID")
	id := userID.(uuid.UUID)

	donationID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		util.BadRequest(c, "invalid id")
		return
	}

	var donation models.Donation
	if err := h.DB.Where("id = ? AND user_id = ?", donationID, id).First(&donation).Error; err != nil {
		util.NotFound(c, "donation not found")
		return
	}
	util.OK(c, donation)
}

func mediaTypeEnabled(s models.StreamSetting, mediaType string) bool {
	switch mediaType {
	case models.MediaTypeYouTube:
		return s.YouTubeEnabled
	case models.MediaTypeTikTok:
		return s.TikTokEnabled
	case models.MediaTypeGIF:
		return s.GIFEnabled
	case models.MediaTypeImage:
		return s.ImageEnabled
	}
	return false
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
