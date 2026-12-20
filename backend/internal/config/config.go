package config

import (
	"os"
	"strconv"
)

type Config struct {
	AppEnv      string
	Port        string
	DatabaseURL string

	PaymentGatewayAPIKey        string
	PaymentGatewayAPISecret     string
	PaymentGatewayWebhookSecret string
	PaymentGatewayBaseURL       string
	PaymentGatewayWebhookBase   string
	PublicBaseURL               string
	AdminEmails                 []string

	InternalAPIToken string
	CORSOrigins      []string

	CloudinaryCloudName string
	CloudinaryAPIKey    string
	CloudinaryAPISecret string
}

func Load() *Config {
	base := firstNonEmptyEnv("PAYMENT_GATEWAY_BASE_URL", "ZACRYPT_BASE_URL")
	if base == "" {
		base = "http://localhost:3000"
	}
	return &Config{
		AppEnv:                      getEnv("APP_ENV", "development"),
		Port:                        getEnv("PORT", "8080"),
		DatabaseURL:                 getEnv("DATABASE_URL", ""),
		PaymentGatewayAPIKey:        firstNonEmptyEnv("PAYMENT_GATEWAY_API_KEY", "ZACRYPT_API_KEY"),
		PaymentGatewayAPISecret:     firstNonEmptyEnv("PAYMENT_GATEWAY_API_SECRET", "ZACRYPT_API_SECRET"),
		PaymentGatewayWebhookSecret: firstNonEmptyEnv("PAYMENT_GATEWAY_WEBHOOK_SECRET", "ZACRYPT_WEBHOOK_SECRET"),
		PaymentGatewayBaseURL:       base,
		PaymentGatewayWebhookBase:   firstNonEmptyEnv("PAYMENT_GATEWAY_WEBHOOK_BASE_URL", "ZACRYPT_WEBHOOK_BASE_URL"),
		PublicBaseURL:               getEnv("NEXT_PUBLIC_APP_URL", "http://localhost"),
		AdminEmails:                 splitCSV(getEnv("ADMIN_EMAILS", "")),
		InternalAPIToken:            getEnv("INTERNAL_API_TOKEN", ""),
		CORSOrigins:                 splitCSV(getEnv("CORS_ORIGINS", "http://localhost:3000")),
		CloudinaryCloudName:         getEnv("CLOUDINARY_CLOUD_NAME", ""),
		CloudinaryAPIKey:            getEnv("CLOUDINARY_API_KEY", ""),
		CloudinaryAPISecret:         getEnv("CLOUDINARY_API_SECRET", ""),
	}
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func splitCSV(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
