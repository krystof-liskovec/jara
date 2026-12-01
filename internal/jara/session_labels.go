package jara

import (
	"encoding/base64"
)

func encodeSessionMenuLabel(label string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(label))
}

func decodeSessionMenuLabel(encoded string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(decoded)
}
