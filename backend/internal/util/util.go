package util

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"
)

var (
	usernameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_]{2,29})$`)
	emailRe    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

func ValidUsername(u string) bool { return usernameRe.MatchString(u) }

func ValidEmail(e string) bool { return emailRe.MatchString(e) }

// NextOrderID menghasilkan order_id unik: DON-YYYYMMDD-HHMMSS-XXXXXX
// Unik tanpa perlu sequence, aman dari race condition.
func NextOrderID() string {
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		panic(err)
	}
	return fmt.Sprintf("DON-%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(suffix))
}

// FormatBTC formats integer satoshis into an 8-decimal BTC string (e.g. 1000 -> "0.00001000 BTC").
func FormatBTC(sats int64) string {
	neg := sats < 0
	if neg {
		sats = -sats
	}
	whole := sats / 100_000_000
	rem := sats % 100_000_000
	out := fmt.Sprintf("%d.%08d BTC", whole, rem)
	if neg {
		return "-" + out
	}
	return out
}

// USDCentsToString formats integer USD cents as a 2-decimal string (e.g. 100 -> "1.00").
func USDCentsToString(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	out := fmt.Sprintf("%d.%02d", cents/100, cents%100)
	if neg {
		return "-" + out
	}
	return out
}

// FormatUSD formats integer USD cents as a human-readable USD string (e.g. 100 -> "$1.00 USD").
func FormatUSD(cents int64) string {
	if cents < 0 {
		return "-$" + USDCentsToString(-cents) + " USD"
	}
	return "$" + USDCentsToString(cents) + " USD"
}
