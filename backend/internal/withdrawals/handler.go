package withdrawals

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"mediashare/backend/internal/logger"
	"mediashare/backend/internal/models"
	"mediashare/backend/internal/util"
	"mediashare/backend/internal/zacrypt"
)

const (
	minWithdrawCents = int64(100)        // $1.00 USD
	maxWithdrawCents = int64(10_000_000) // $100,000.00 USD
	maxPending       = 3
)

var (
	ErrInsufficient   = errors.New("insufficient balance")
	ErrTooManyPending = errors.New("too many pending withdrawals")
)

type Handler struct {
	DB      *gorm.DB
	Zacrypt *zacrypt.Client
}

type createRequest struct {
	Amount    int64  `json:"amount" binding:"required"` // integer USD cents
	Currency  string `json:"currency"`
	ToAddress string `json:"toAddress" binding:"required"`
}

type withdrawalResponse struct {
	ID           string `json:"id"`
	Amount       int64  `json:"amount"` // USD cents
	PlatformFee  int64  `json:"platformFee"`
	NetAmount    int64  `json:"netAmount"`
	Currency     string `json:"currency"`
	CryptoAmount string `json:"cryptoAmount"`
	ToAddress    string `json:"toAddress"`
	Status       string `json:"status"`
	TxUrl        string `json:"txUrl"`
	ErrorMessage string `json:"errorMessage"`
	CreatedAt    string `json:"createdAt"`
}

// Create POST /withdrawals — request penarikan dengan Debit-First Escrow.
// Saldo disimpan dalam integer USD cents; konversi ke satoshi BTC dihitung
// secara otoritatif oleh Zacrypt GET /v1/currencies?amount_usd=... tanpa platform fee TipChain.
func (h *Handler) Create(c *gin.Context) {
	userID, _ := c.Get("userID")
	uid := userID.(uuid.UUID)

	var req createRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		util.BadRequest(c, "invalid data")
		return
	}
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	if req.Currency == "" {
		req.Currency = "BTC"
	}
	req.ToAddress = strings.TrimSpace(req.ToAddress)

	if req.Amount < minWithdrawCents {
		util.Error(c, http.StatusBadRequest, "minimum withdrawal is "+util.FormatUSD(minWithdrawCents))
		return
	}
	if req.Amount > maxWithdrawCents {
		util.Error(c, http.StatusBadRequest, "maximum withdrawal is "+util.FormatUSD(maxWithdrawCents))
		return
	}
	if req.Currency != "BTC" {
		util.Error(c, http.StatusBadRequest, "unsupported currency: only BTC withdrawals are supported")
		return
	}
	if !validAddress(req.Currency, req.ToAddress) {
		util.Error(c, http.StatusBadRequest, "invalid "+req.Currency+" address")
		return
	}
	if !zacrypt.IsConfigured(h.Zacrypt) {
		util.Error(c, http.StatusServiceUnavailable, "withdrawal provider unavailable")
		return
	}

	// No TipChain platform fee — handled non-custodially by Zacrypt.
	platformFee := int64(0)
	netAmount := req.Amount
	usdStr := util.USDCentsToString(netAmount)

	coins, quoteErr := h.Zacrypt.FetchCurrenciesForUSD(c.Request.Context(), usdStr)
	if quoteErr != nil {
		logger.From(c).Warn("withdraw.quote_failed", "amount_usd", usdStr, "error", quoteErr)
		util.Error(c, http.StatusServiceUnavailable, "failed to fetch live BTC conversion rate")
		return
	}
	var btcCoin *zacrypt.Currency
	for i := range coins {
		if strings.EqualFold(coins[i].Code, "BTC") || strings.EqualFold(coins[i].Currency, "BTC") {
			btcCoin = &coins[i]
			break
		}
	}
	if btcCoin == nil || (btcCoin.QuoteAvailable != nil && !*btcCoin.QuoteAvailable) || btcCoin.EstimatedUnits <= 0 {
		util.Error(c, http.StatusServiceUnavailable, "BTC quote is currently unavailable")
		return
	}
	if btcCoin.EstimatedUnits < zacrypt.MinInvoiceSats {
		msg := "withdrawal amount is below minimum BTC payout (" + util.FormatBTC(zacrypt.MinInvoiceSats) + ")"
		if btcCoin.MinAmountUSD != "" {
			msg = "minimum BTC withdrawal is approximately $" + btcCoin.MinAmountUSD + " USD"
		}
		util.Error(c, http.StatusBadRequest, msg)
		return
	}

	amountSats := btcCoin.EstimatedUnits
	cryptoAmountStr := btcCoin.EstimatedAmount
	if cryptoAmountStr == "" {
		cryptoAmountStr = zacrypt.SatsToBTCString(amountSats)
	}

	var err error
	var w *models.Withdrawal

	// STEP 1: Lock Wallet (FOR UPDATE), verify ledger, check pending limit, debit USD cents atomically.
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		var wl models.Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", uid).First(&wl).Error; err != nil {
			return err
		}

		var ledgerBalance int64
		if err := tx.Model(&models.WalletTransaction{}).
			Where("wallet_id = ?", wl.ID).
			Select("COALESCE(SUM(CASE WHEN type = ? THEN amount ELSE -amount END), 0)", models.LedgerCredit).
			Scan(&ledgerBalance).Error; err != nil {
			return err
		}
		if ledgerBalance < 0 {
			ledgerBalance = 0
		}
		if wl.Balance != ledgerBalance {
			wl.Balance = ledgerBalance
		}

		if wl.Balance < req.Amount {
			return ErrInsufficient
		}

		var pending int64
		if err := tx.Model(&models.Withdrawal{}).
			Where("user_id = ? AND status IN ?", uid, []string{models.WithdrawalPending, models.WithdrawalProcessing}).
			Count(&pending).Error; err != nil {
			return err
		}
		if pending >= maxPending {
			return ErrTooManyPending
		}

		w = &models.Withdrawal{
			UserID:       uid,
			Amount:       req.Amount,
			PlatformFee:  platformFee,
			NetAmount:    netAmount,
			Currency:     req.Currency,
			CryptoAmount: cryptoAmountStr,
			ToAddress:    req.ToAddress,
			Status:       models.WithdrawalProcessing,
		}
		if err := tx.Create(w).Error; err != nil {
			return err
		}

		before := wl.Balance
		after := before - req.Amount
		if err := tx.Model(&wl).Update("balance", after).Error; err != nil {
			return err
		}

		ledger := &models.WalletTransaction{
			WalletID:      wl.ID,
			Type:          models.LedgerDebit,
			Amount:        req.Amount,
			BalanceBefore: before,
			BalanceAfter:  after,
			ReferenceType: models.RefTypeWithdrawal,
			ReferenceID:   w.ID,
			Description:   "Withdrawal to " + w.ToAddress,
		}
		return tx.Create(ledger).Error
	})

	if err != nil {
		if errors.Is(err, ErrInsufficient) {
			util.Error(c, http.StatusBadRequest, "insufficient balance")
			return
		}
		if errors.Is(err, ErrTooManyPending) {
			util.Error(c, http.StatusTooManyRequests, "too many pending withdrawals")
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			util.NotFound(c, "wallet not found")
			return
		}
		util.InternalError(c, "failed to initiate withdrawal")
		return
	}

	// STEP 2: Call Zacrypt non-custodial withdrawal API after escrow debit.
	res, apiErr := h.Zacrypt.RequestWithdrawal(c.Request.Context(), req.ToAddress, amountSats, 0)
	if apiErr != nil {
		msg := "withdrawal failed"
		if apiErr.Error() != "" {
			msg = apiErr.Error()
		}
		var zacryptAPIErr *zacrypt.APIError
		isDefinitiveRejection := errors.As(apiErr, &zacryptAPIErr) && (res == nil || res.ID == "")
		if isDefinitiveRejection {
			_ = h.DB.Transaction(func(tx *gorm.DB) error {
				var wl models.Wallet
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("user_id = ?", uid).First(&wl).Error; err != nil {
					return err
				}
				var currentW models.Withdrawal
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("id = ?", w.ID).First(&currentW).Error; err != nil {
					return err
				}
				if currentW.Status != models.WithdrawalProcessing {
					return nil
				}
				before := wl.Balance
				after := before + w.Amount
				if err := tx.Model(&wl).Update("balance", after).Error; err != nil {
					return err
				}
				refundLedger := &models.WalletTransaction{
					WalletID:      wl.ID,
					Type:          models.LedgerCredit,
					Amount:        w.Amount,
					BalanceBefore: before,
					BalanceAfter:  after,
					ReferenceType: models.RefTypeWithdrawal,
					ReferenceID:   w.ID,
					Description:   "Refund failed withdrawal to " + w.ToAddress,
				}
				if err := tx.Create(refundLedger).Error; err != nil {
					return err
				}
				return tx.Model(&currentW).Updates(map[string]any{
					"status":        models.WithdrawalFailed,
					"error_message": trimErr(msg),
				}).Error
			})
			logger.From(c).Warn("withdraw.api_rejected_refunded", "user_id", uid, "amount_cents", req.Amount, "error", msg)
			h.audit(uid, w, "FAILED")
			// Return 503 (never 502) so Cloudflare preserves JSON error body.
			util.Error(c, http.StatusServiceUnavailable, "withdrawal rejected by provider")
			return
		}

		h.DB.Model(w).Update("error_message", trimErr("pending verification: "+msg))
		logger.From(c).Error("withdraw.ambiguous_state_held", "user_id", uid, "withdrawal_id", w.ID, "error", msg)
		h.audit(uid, w, "PROCESSING_HELD")
		util.Error(c, http.StatusAccepted, "withdrawal is being processed and verified")
		return
	}

	// STEP 3: Update withdrawal record with Zacrypt PSBT metadata.
	finalStatus := models.WithdrawalProcessing
	auditEvent := "REQUESTED"
	if res.Status == "broadcasted" || res.Status == "confirmed" {
		finalStatus = models.WithdrawalCompleted
		auditEvent = "COMPLETED"
	}
	resAmount := res.Amount
	if resAmount == "" {
		resAmount = cryptoAmountStr
	}
	if err := h.DB.Model(w).Updates(map[string]any{
		"status":        finalStatus,
		"crypto_amount": resAmount,
		"fee":           res.Fee,
		"ref_id":        res.ID,
		"tx_url":        res.TxURL,
		"error_message": "",
	}).Error; err != nil {
		logger.From(c).Error("withdraw.update_status_error", "withdrawal_id", w.ID, "error", err)
	}
	w.Status = finalStatus
	w.CryptoAmount = resAmount
	w.Fee = res.Fee
	w.RefID = res.ID
	w.TxURL = res.TxURL

	h.audit(uid, w, auditEvent)
	logger.From(c).Info("withdraw.requested", "user_id", uid, "amount_cents", req.Amount, "amount_sats", amountSats, "currency", req.Currency, "gateway_status", res.Status)

	util.Created(c, toResponse(w))
}

// List GET /withdrawals — riwayat penarikan user.
func (h *Handler) List(c *gin.Context) {
	userID, _ := c.Get("userID")
	uid := userID.(uuid.UUID)

	var list []models.Withdrawal
	if err := h.DB.Where("user_id = ?", uid).Order("created_at DESC").Limit(50).Find(&list).Error; err != nil {
		util.InternalError(c, "failed to load withdrawals")
		return
	}
	out := make([]withdrawalResponse, 0, len(list))
	for _, w := range list {
		out = append(out, toResponse(&w))
	}
	util.OK(c, out)
}

func toResponse(w *models.Withdrawal) withdrawalResponse {
	return withdrawalResponse{
		ID:           w.ID.String(),
		Amount:       w.Amount,
		PlatformFee:  w.PlatformFee,
		NetAmount:    w.NetAmount,
		Currency:     w.Currency,
		CryptoAmount: w.CryptoAmount,
		ToAddress:    w.ToAddress,
		Status:       w.Status,
		TxUrl:        w.TxURL,
		ErrorMessage: w.ErrorMessage,
		CreatedAt:    w.CreatedAt.Format("2006-01-02 15:04:05"),
	}
}

func (h *Handler) audit(userID uuid.UUID, w *models.Withdrawal, event string) {
	h.DB.Create(&models.AuditLog{
		ActorID:      userID,
		Action:       "WITHDRAWAL_" + event,
		ResourceType: "WITHDRAWAL",
		ResourceID:   w.ID.String(),
		Metadata:     `{"amount":"` + strconv.FormatInt(w.Amount, 10) + `","currency":"` + w.Currency + `"}`,
		CreatedAt:    time.Now(),
	})
}

func trimErr(s string) string {
	if len(s) > 500 {
		return s[:500]
	}
	return s
}

func validAddress(currency, addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	switch strings.ToUpper(currency) {
	case "BTC":
		if regexp.MustCompile(`^(bc1|tb1|bcrt1)[a-zA-HJ-NP-Z0-9]{25,87}$`).MatchString(addr) {
			return true
		}
		return regexp.MustCompile(`^[13mn2][a-km-zA-HJ-NP-Z1-9]{25,34}$`).MatchString(addr)
	case "SOL":
		return regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`).MatchString(addr)
	default:
		return regexp.MustCompile(`^[a-zA-Z0-9]{25,100}$`).MatchString(addr)
	}
}
