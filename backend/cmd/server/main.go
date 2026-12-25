package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"mediashare/backend/internal/admin"
	"mediashare/backend/internal/auth"
	"mediashare/backend/internal/config"
	"mediashare/backend/internal/database"
	"mediashare/backend/internal/donations"
	"mediashare/backend/internal/logger"
	"mediashare/backend/internal/media"
	"mediashare/backend/internal/middleware"
	"mediashare/backend/internal/models"
	"mediashare/backend/internal/payments"
	"mediashare/backend/internal/realtime"
	"mediashare/backend/internal/streamsettings"
	"mediashare/backend/internal/users"
	"mediashare/backend/internal/wallets"
	"mediashare/backend/internal/widgets"
	"mediashare/backend/internal/withdrawals"
	"mediashare/backend/internal/zacrypt"
)

func main() {
	cfg := config.Load()
	logger.Init(cfg.AppEnv)

	if cfg.DatabaseURL == "" {
		slog.Error("DATABASE_URL wajib diisi")
		os.Exit(1)
	}
	if cfg.InternalAPIToken == "" {
		slog.Error("INTERNAL_API_TOKEN kosong — endpoint internal DIBLOKIR")
		os.Exit(1)
	}
	if strings.HasPrefix(cfg.InternalAPIToken, "CHANGE_ME") {
		if cfg.AppEnv == "production" {
			slog.Error("INTERNAL_API_TOKEN masih placeholder — WAJIB diganti sebelum production")
			os.Exit(1)
		}
		slog.Warn("INTERNAL_API_TOKEN masih placeholder (CHANGE_ME) — ganti sebelum production")
	}

	db, err := database.Connect(cfg.DatabaseURL)
	if err != nil {
		slog.Error("gagal konek database", "error", err)
		os.Exit(1)
	}
	if err := database.AutoMigrate(db); err != nil {
		slog.Error("gagal migrasi database", "error", err)
		os.Exit(1)
	}
	ensureDefaultStreamSettings(db)
	promoteAdmins(db, cfg.AdminEmails)

	zacryptClient := zacrypt.New(
		cfg.PaymentGatewayAPIKey,
		cfg.PaymentGatewayAPISecret,
		cfg.PaymentGatewayWebhookSecret,
		cfg.PaymentGatewayBaseURL,
	)

	r := setupRouter(cfg, db, zacryptClient)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		slog.Info("server started", "port", cfg.Port, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	slog.Info("server stopped")
}

func setupRouter(cfg *config.Config, db *gorm.DB, zacryptClient *zacrypt.Client) *gin.Engine {
	if cfg.AppEnv == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"})
	r.Use(gin.Recovery())
	r.Use(middleware.MaxBodyBytes(1 << 20)) // 1 MiB max body size
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.RequestID())
	r.Use(logger.Middleware())
	r.Use(middleware.RequestLog())

	// CORS — hanya origin terdaftar.
	r.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.CORSOrigins,
		AllowMethods:     []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", middleware.HeaderInternalToken, middleware.HeaderUserID},
		ExposeHeaders:    []string{},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	api := r.Group("/api")

	hub := realtime.NewHub()

	authH := &auth.Handler{DB: db, AdminEmails: cfg.AdminEmails}
	usersH := &users.Handler{DB: db}
	donationsH := &donations.Handler{DB: db, Zacrypt: zacryptClient, Config: cfg}
	paymentsH := &payments.Handler{DB: db, Zacrypt: zacryptClient, Hub: hub}
	walletsH := &wallets.Handler{DB: db}
	mediaH := &media.Handler{DB: db, Hub: hub}
	widgetsH := &widgets.Handler{DB: db, Hub: hub, PublicBaseURL: cfg.PublicBaseURL}
	settingsH := &streamsettings.Handler{DB: db}
	adminH := &admin.Handler{DB: db}
	withdrawalsH := &withdrawals.Handler{DB: db, Zacrypt: zacryptClient}

	// ---- Public (rate limited) ----
	api.GET("/users/:username", middleware.RateLimit(120, time.Minute), usersH.PublicProfile)
	api.POST("/donations", middleware.RateLimit(10, time.Minute), donationsH.Create)

	// ---- Zacrypt webhook (HMAC-SHA256 verified + live cross-check, rate limited) ----
	api.POST("/webhooks/crypto", middleware.RateLimit(120, time.Minute), paymentsH.WebhookCrypto)

	// ---- Daftar metode pembayaran crypto ----
	api.GET("/payments/currencies", middleware.RateLimit(60, time.Minute), paymentsH.Currencies)

	// ---- Status pembayaran (publik, untuk halaman payment donor) ----
	api.GET("/payments/:orderId/status", middleware.RateLimit(120, time.Minute), paymentsH.Status)

	// ---- Widget polling (public, rate limited khusus) ----
	widgetGroup := api.Group("/widgets/mediashare")
	widgetGroup.GET("/config", middleware.RateLimit(120, time.Minute), widgetsH.Config)
	widgetGroup.GET("/media", middleware.RateLimit(120, time.Minute), widgetsH.NextMedia)
	widgetGroup.GET("/stream", middleware.RateLimit(120, time.Minute), widgetsH.Stream)
	widgetGroup.POST("/:id/complete", middleware.RateLimit(120, time.Minute), widgetsH.Complete)

	// ---- QR widget (public) ----
	api.GET("/widgets/qr/data", middleware.RateLimit(120, time.Minute), widgetsH.QRData)

	// ---- Internal (hanya dari Next.js server via INTERNAL_API_TOKEN) ----
	internal := api.Group("", middleware.InternalAuth(cfg.InternalAPIToken))
	internal.Use(middleware.RateLimit(300, time.Minute))
	internal.POST("/auth/register", middleware.RateLimit(10, time.Minute), authH.Register)
	internal.POST("/auth/login", middleware.RateLimit(10, time.Minute), authH.Login)
	internal.POST("/auth/verify-credentials", middleware.RateLimit(30, time.Minute), authH.VerifyCredentials)
	internal.POST("/auth/oauth", middleware.RateLimit(30, time.Minute), authH.OAuthLogin)

	// Backfill crypto lama (protected oleh INTERNAL_API_TOKEN).
	internal.POST("/dev/backfill-crypto", middleware.RateLimit(10, time.Minute), paymentsH.DevBackfill)

	authed := internal.Group("", middleware.UserID())
	authed.Use(middleware.RateLimitUser(600, time.Minute))
	authed.GET("/auth/me", authH.Me)
	authed.GET("/users/me", authH.Me)
	authed.PATCH("/users/me", middleware.RateLimitUser(30, time.Minute), usersH.UpdateMe)
	authed.GET("/dashboard/stats", adminH.DashboardStats)

	// ---- Admin (khusus role ADMIN) ----
	authed.GET("/admin/users", middleware.RateLimitUser(120, time.Minute), adminH.ListUsers)
	authed.GET("/admin/stats", middleware.RateLimitUser(120, time.Minute), adminH.GlobalStats)
	authed.GET("/admin/config", middleware.RateLimitUser(120, time.Minute), adminH.GetConfig)
	authed.PATCH("/admin/config", middleware.RateLimitUser(30, time.Minute), adminH.UpdateConfig)

	authed.GET("/wallet", walletsH.Summary)
	authed.GET("/wallet/transactions", walletsH.Transactions)

	authed.GET("/donations", donationsH.List)
	authed.GET("/donations/:id", donationsH.Get)

	authed.GET("/media", mediaH.List)
	authed.POST("/media/test", middleware.RateLimitUser(30, time.Minute), mediaH.Test)
	authed.POST("/media/:id/approve", middleware.RateLimitUser(60, time.Minute), mediaH.Approve)
	authed.POST("/media/:id/reject", middleware.RateLimitUser(60, time.Minute), mediaH.Reject)

	authed.GET("/stream-settings", settingsH.Get)
	authed.PATCH("/stream-settings", middleware.RateLimitUser(60, time.Minute), settingsH.Update)
	authed.POST("/stream-settings/regenerate-key", middleware.RateLimitUser(30, time.Minute), settingsH.RegenerateKey)

	// ---- Withdraw ----
	authed.POST("/withdrawals", middleware.RateLimitUser(10, time.Minute), withdrawalsH.Create)
	authed.GET("/withdrawals", withdrawalsH.List)

	r.GET("/healthz", func(c *gin.Context) {
		sqlDB, _ := db.DB()
		if err := sqlDB.PingContext(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	return r
}

// ensureDefaultStreamSettings ensures every user has USD wallet currency and >= 100 cents ($1.00 USD) minimum donation.
func ensureDefaultStreamSettings(db *gorm.DB) {
	db.Model(&models.Wallet{}).Where("currency <> ? AND balance = 0", "USD").Update("currency", "USD")
	db.Model(&models.StreamSetting{}).Where("minimum_donation = ? OR minimum_donation < ?", 30000, 100).Update("minimum_donation", 100)

	var users []models.User
	db.Find(&users)
	for _, u := range users {
		var count int64
		db.Model(&models.StreamSetting{}).Where("user_id = ?", u.ID).Count(&count)
		if count == 0 {
			db.Create(&models.StreamSetting{
				UserID:          u.ID,
				StreamKey:       randomHex(32),
				MinimumDonation: 100,
				DefaultDuration: 10,
				YouTubeEnabled:  true,
				TikTokEnabled:   true,
				GIFEnabled:      true,
				ImageEnabled:    true,
				ShowDonorName:   true,
				ShowMessage:     true,
				ShowAmount:      true,
			})
		}
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// promoteAdmins menetapkan role ADMIN untuk email pada env ADMIN_EMAILS.
func promoteAdmins(db *gorm.DB, adminEmails []string) {
	if len(adminEmails) == 0 {
		return
	}
	for _, email := range adminEmails {
		email = strings.ToLower(strings.TrimSpace(email))
		if email == "" {
			continue
		}
		db.Model(&models.User{}).Where("LOWER(email) = ?", email).Update("role", models.RoleAdmin)
	}
}
