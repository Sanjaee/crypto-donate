package withdrawals

import (
	"errors"
	"fmt"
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
	"mediashare/backend/internal/plisio"
	"mediashare/backend/internal/util"
)

const (
	minWithdrawCents = 500 // $5.00
	maxWithdrawCents = 5000000 // $50k
	maxPending       = 3
)

var (
	ErrInsufficient   = errors.New("insufficient balance")
	ErrTooManyPending = errors.New("too many pending withdrawals")
)

type Handler struct {
	DB     *gorm.DB
	Plisio *plisio.Client
}

type createRequest struct {
	Amount    int64  `json:"amount" binding:"required"`
	Currency  string `json:"currency" binding:"required"`
	ToAddress string `json:"toAddress" binding:"required"`
}

type withdrawalResponse struct {
	ID           string `json:"id"`
	Amount       int64  `json:"amount"`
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

// Create POST /withdrawals — request penarikan dengan Exchange-Grade Debit-First Escrow.
// Saldo dikunci (SELECT ... FOR UPDATE) dan didebit ke dalam transaksi DB SEBELUM
// memanggil API eksternal untuk mencegah Race Condition / Double-Spend attack.
func (h *Handler) Create(c *gin.Context) {
	userID, _ := c.Get("userID")
	uid := userID.(uuid.UUID)

	var req createRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		util.BadRequest(c, "invalid data")
		return
	}
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	req.ToAddress = strings.TrimSpace(req.ToAddress)

	if req.Amount < minWithdrawCents {
		util.Error(c, http.StatusBadRequest, "minimum withdrawal is $5.00")
		return
	}
	if req.Amount > maxWithdrawCents {
		util.Error(c, http.StatusBadRequest, "maximum withdrawal is $50,000")
		return
	}
	if !validAddress(req.Currency, req.ToAddress) {
		util.Error(c, http.StatusBadRequest, "invalid "+req.Currency+" address")
		return
	}
	if !plisio.IsConfigured(h.Plisio) {
		util.Error(c, http.StatusServiceUnavailable, "withdrawal provider unavailable")
		return
	}

	// Daftar currency + rate (dari mapping API).
	currencies, err := h.Plisio.GetCurrencies("")
	if err != nil {
		logger.From(c).Warn("withdraw.currencies_error", "error", err)
		util.InternalError(c, "currency rate unavailable")
		return
	}
	var priceUsd float64
	found := false
	for _, cur := range currencies {
		if cur.Maintenance {
			continue
		}
		if cur.Currency == req.Currency || cur.Cid == req.Currency {
			if f, err := strconv.ParseFloat(fmt.Sprintf("%v", cur.PriceUSD), 64); err == nil && f > 0 {
				priceUsd = f
				found = true
			}
			break
		}
	}
	if !found {
		util.Error(c, http.StatusBadRequest, "unsupported currency")
		return
	}

	platformFee := req.Amount * models.GetPlatformFee(h.DB) / 100
	netAmount := req.Amount - platformFee
	if netAmount <= 0 {
		util.Error(c, http.StatusBadRequest, "invalid net amount")
		return
	}

	cryptoAmount := float64(netAmount) / 100.0 / priceUsd
	cryptoAmountStr := strconv.FormatFloat(cryptoAmount, 'f', 8, 64)

	var w *models.Withdrawal

	// STEP 1: Kunci baris Wallet (FOR UPDATE), rekonsiliasi buku besar (ledger),
	// cek antrian pending, dan DEBIT saldo terlebih dahulu (Escrow Hold).
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		var wl models.Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", uid).First(&wl).Error; err != nil {
			return err
		}

		// Verifikasi integritas saldo terhadap ledger (SUM CREDIT - SUM DEBIT)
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
			UserID:      uid,
			Amount:      req.Amount,
			PlatformFee: platformFee,
			NetAmount:   netAmount,
			Currency:    req.Currency,
			ToAddress:   req.ToAddress,
			Status:      models.WithdrawalProcessing,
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

	// STEP 2: Panggil API Plisio setelah saldo ter-lock & ter-debit.
	res, apiErr := h.Plisio.Withdraw(req.Currency, req.ToAddress, cryptoAmountStr, "normal")
	if apiErr != nil {
		msg := "withdrawal failed"
		if apiErr.Error() != "" {
			msg = apiErr.Error()
		}
		// Hanya refund otomatis bila API secara eksplisit menolak (APIError) dan belum ada transaksi on-chain.
		var plisioAPIErr *plisio.APIError
		isDefinitiveRejection := errors.As(apiErr, &plisioAPIErr) && (res == nil || res.ID == "")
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
			logger.From(c).Warn("withdraw.api_rejected_refunded", "user_id", uid, "amount", req.Amount, "error", msg)
			h.audit(uid, w, "FAILED")
			util.Error(c, http.StatusBadGateway, "withdrawal rejected by provider")
			return
		}

		// Jika timeout / network error ambigu, biarkan status PROCESSING agar tidak bisa di-double-spend
		// sampai direkonsiliasi oleh admin.
		h.DB.Model(w).Update("error_message", trimErr("pending verification: "+msg))
		logger.From(c).Error("withdraw.ambiguous_state_held", "user_id", uid, "withdrawal_id", w.ID, "error", msg)
		h.audit(uid, w, "PROCESSING_HELD")
		util.Error(c, http.StatusAccepted, "withdrawal is being processed and verified")
		return
	}

	// STEP 3: API menyetujui → tandai COMPLETED.
	if err := h.DB.Model(w).Updates(map[string]any{
		"status":        models.WithdrawalCompleted,
		"crypto_amount": res.Amount,
		"fee":           res.Fee,
		"ref_id":        res.ID,
		"tx_url":        res.TxURL,
		"error_message": "",
	}).Error; err != nil {
		logger.From(c).Error("withdraw.update_completed_error", "withdrawal_id", w.ID, "error", err)
	}
	w.Status = models.WithdrawalCompleted
	w.CryptoAmount = res.Amount
	w.TxURL = res.TxURL

	h.audit(uid, w, "COMPLETED")
	logger.From(c).Info("withdraw.completed", "user_id", uid, "amount", req.Amount, "currency", req.Currency)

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
		return regexp.MustCompile(`^(bc1|[13])[a-zA-HJ-NP-Z0-9]{25,39}$`).MatchString(addr)
	case "ETH", "USDC", "USDT":
		return regexp.MustCompile(`^0x[a-fA-F0-9]{40}$`).MatchString(addr)
	case "LTC":
		return regexp.MustCompile(`^[LM3][a-km-zA-HJ-NP-Z1-9]{26,33}$`).MatchString(addr)
	case "BCH":
		return regexp.MustCompile(`^[pq][a-zA-HJ-NP-Z0-9]{41}$`).MatchString(addr)
	case "DOGE":
		return regexp.MustCompile(`^D[a-zA0-9]{33}$`).MatchString(addr)
	case "XRP":
		return regexp.MustCompile(`^r[a-zA-Z0-9]{24,34}$`).MatchString(addr)
	case "SOL":
		return regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`).MatchString(addr)
	case "BNB":
		return regexp.MustCompile(`^bnb1[a-zA-HJ-NP-Z0-9]{38}$`).MatchString(addr)
	default:
		return regexp.MustCompile(`^[a-zA-Z0-9]{25,100}$`).MatchString(addr)
	}
}