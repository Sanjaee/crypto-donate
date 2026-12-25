package payments

import (
	"encoding/json"
	"testing"

	"mediashare/backend/internal/models"
)

func TestComputeMediaDuration(t *testing.T) {
	tests := []struct {
		name        string
		amountCents int64
		setting     *models.StreamSetting
		want        int
	}{
		{
			name:        "nil setting $1.00 defaults to 10s",
			amountCents: 100,
			setting:     nil,
			want:        10,
		},
		{
			name:        "nil setting $25.00 scales to 250s",
			amountCents: 2500,
			setting:     nil,
			want:        250,
		},
		{
			name:        "$1.00 at 10s/$1",
			amountCents: 100,
			setting:     &models.StreamSetting{DefaultDuration: 10},
			want:        10,
		},
		{
			name:        "$2.50 at 10s/$1",
			amountCents: 250,
			setting:     &models.StreamSetting{DefaultDuration: 10},
			want:        25,
		},
		{
			name:        "$25.00 at 10s/$1",
			amountCents: 2500,
			setting:     &models.StreamSetting{DefaultDuration: 10},
			want:        250,
		},
		{
			name:        "$25.00 at 15s/$1",
			amountCents: 2500,
			setting:     &models.StreamSetting{DefaultDuration: 15},
			want:        375,
		},
		{
			name:        "$1000.00 capped at 3600s",
			amountCents: 100000,
			setting:     &models.StreamSetting{DefaultDuration: 10},
			want:        3600,
		},
		{
			name:        "sub-$1 floors at baseSec",
			amountCents: 50,
			setting:     &models.StreamSetting{DefaultDuration: 10},
			want:        10,
		},
		{
			name:        "min clamp 3s when baseSec below 3",
			amountCents: 100,
			setting:     &models.StreamSetting{DefaultDuration: 2},
			want:        3,
		},
		{
			name:        "donation tier overrides scaled duration",
			amountCents: 2500,
			setting: &models.StreamSetting{
				DefaultDuration: 10,
				DonationTiers:   json.RawMessage(`[{"amount":1000,"duration":60},{"amount":2000,"duration":120}]`),
			},
			want: 120,
		},
		{
			name:        "unmatched donation tier keeps scaled duration",
			amountCents: 500,
			setting: &models.StreamSetting{
				DefaultDuration: 10,
				DonationTiers:   json.RawMessage(`[{"amount":1000,"duration":60}]`),
			},
			want: 50,
		},
		{
			name:        "donation tier capped at 3600s",
			amountCents: 5000,
			setting: &models.StreamSetting{
				DefaultDuration: 10,
				DonationTiers:   json.RawMessage(`[{"amount":2500,"duration":7200}]`),
			},
			want: 3600,
		},
		{
			name:        "tier with zero duration is ignored",
			amountCents: 2500,
			setting: &models.StreamSetting{
				DefaultDuration: 10,
				DonationTiers:   json.RawMessage(`[{"amount":2000,"duration":0}]`),
			},
			want: 250,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeMediaDuration(tc.amountCents, tc.setting)
			if got != tc.want {
				t.Fatalf("computeMediaDuration(%d) = %d, want %d", tc.amountCents, got, tc.want)
			}
		})
	}
}
