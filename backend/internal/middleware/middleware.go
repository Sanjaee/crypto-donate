package middleware

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"mediashare/backend/internal/logger"
)

const (
	HeaderInternalToken = "X-Internal-Token"
	HeaderUserID        = "X-User-ID"
	HeaderRequestID     = "X-Request-ID"
)

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := c.GetHeader(HeaderRequestID)
		if rid == "" || len(rid) > 64 {
			rid = uuid.NewString()
		}
		c.Set("requestID", rid)
		c.Header(HeaderRequestID, rid)
		c.Next()
	}
}

// MaxBodyBytes membatasi ukuran body HTTP untuk mencegah memory exhaustion DoS.
func MaxBodyBytes(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// SecurityHeaders menambahkan header keamanan standar pada setiap response API.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// InternalAuth memverifikasi token antar-service (Next.js <-> Go API).
// Token hanya diketahui server; request dari browser ke /api tanpa token
// akan ditolak (403).
func InternalAuth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if token == "" {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal token not configured"})
			return
		}
		got := c.GetHeader(HeaderInternalToken)
		if got == "" || !secureEqual(got, token) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
		c.Next()
	}
}

// UserID memastikan X-User-ID tersedia dan valid UUID.
func UserID() gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetHeader(HeaderUserID)
		id, err := uuid.Parse(uid)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing or invalid user id"})
			return
		}
		c.Set("userID", id)
		logger.With(c, "user_id", id)
		c.Next()
	}
}

// RequestLog mencatat akses log HTTP terstruktur (request_id, method, path,
// status, durasi, IP, user agent). Harus dijalankan setelah logger.Middleware().
func RequestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		logger.From(c).Info("http_request",
			"method", c.Request.Method,
			"path", c.FullPath(),
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", ClientIP(c),
			"user_agent", c.Request.UserAgent(),
		)
	}
}

// RateLimit sederhana (in-memory sliding window per IP+route).
// Cocok untuk MVP single-instance. Jika multi-instance, gunakan Redis.
func RateLimit(limit int, window time.Duration) gin.HandlerFunc {
	type bucket struct {
		count    int
		windowAt time.Time
	}
	var (
		mu      sync.Mutex
		buckets = make(map[string]*bucket)
	)
	return func(c *gin.Context) {
		key := c.ClientIP() + "|" + c.FullPath()
		now := time.Now()

		mu.Lock()
		b, ok := buckets[key]
		if !ok || now.Sub(b.windowAt) > window {
			b = &bucket{count: 0, windowAt: now}
			buckets[key] = b
		}
		b.count++
		count := b.count
		mu.Unlock()

		if count > limit {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "too many requests"})
			return
		}
		c.Next()
	}
}

// RateLimitUser membatasi request per user (X-User-ID) + route.
// Harus dipakai SETELAH middleware UserID.
func RateLimitUser(limit int, window time.Duration) gin.HandlerFunc {
	type bucket struct {
		count    int
		windowAt time.Time
	}
	var (
		mu      sync.Mutex
		buckets = make(map[string]*bucket)
	)
	return func(c *gin.Context) {
		uid, _ := c.Get("userID")
		key := "u:" + uid.(uuid.UUID).String() + "|" + c.FullPath()
		now := time.Now()

		mu.Lock()
		b, ok := buckets[key]
		if !ok || now.Sub(b.windowAt) > window {
			b = &bucket{count: 0, windowAt: now}
			buckets[key] = b
		}
		b.count++
		count := b.count
		mu.Unlock()

		if count > limit {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "too many requests"})
			return
		}
		c.Next()
	}
}

func secureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func ClientIP(c *gin.Context) string {
	if forwarded := c.GetHeader("X-Forwarded-For"); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		if len(parts) > 0 {
			return strings.TrimSpace(parts[0])
		}
	}
	return c.ClientIP()
}
