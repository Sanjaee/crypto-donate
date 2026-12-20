package zacrypt

import (
	"encoding/base64"

	"github.com/skip2/go-qrcode"
)

// QRDataURI encodes a Bitcoin deposit address or BIP21 URI into a PNG data URI
// for rendering white-label payment QR codes directly in the browser.
func QRDataURI(text string, size int) string {
	if text == "" {
		return ""
	}
	if size <= 0 {
		size = 256
	}
	png, err := qrcode.Encode(text, qrcode.Medium, size)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}
