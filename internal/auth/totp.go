// Package auth — pure-Go RFC 6238 TOTP (HMAC-SHA1, 6 digits, 30s) and recovery codes.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	TOTPPeriodSeconds = 30
	TOTPDigits        = 6
	TOTPIssuer        = "IncusCenter"
)

// GenerateTOTPSecret creates a cryptographically random 160-bit Base32 secret (unpadded).
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate totp secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

// BuildOTPAuthURI constructs a standard otpauth:// URI for authenticator apps.
func BuildOTPAuthURI(issuer, accountName, secret string) string {
	if issuer == "" {
		issuer = TOTPIssuer
	}
	label := url.PathEscape(issuer) + ":" + url.PathEscape(accountName)
	q := url.Values{}
	q.Set("secret", strings.ToUpper(strings.TrimSpace(secret)))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprintf("%d", TOTPDigits))
	q.Set("period", fmt.Sprintf("%d", TOTPPeriodSeconds))
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

// GenerateTOTPCode computes the 6-digit RFC 6238 code for a given Base32 secret and timestamp.
func GenerateTOTPCode(secret string, at time.Time) (string, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil {
		// Retry with standard padding if caller supplied padded base32.
		key, err = base32.StdEncoding.DecodeString(clean)
		if err != nil {
			return "", fmt.Errorf("invalid base32 totp secret: %w", err)
		}
	}
	counter := uint64(at.UTC().Unix() / TOTPPeriodSeconds)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)

	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	codeInt := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	otp := codeInt % 1000000
	return fmt.Sprintf("%06d", otp), nil
}

// VerifyTOTPCode validates a 6-digit TOTP code allowing +-1 time step (30s) for clock skew.
func VerifyTOTPCode(secret, code string, now time.Time) bool {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	code = strings.ReplaceAll(code, "-", "")
	if len(code) != TOTPDigits {
		return false
	}
	for _, delta := range []int64{-1, 0, 1} {
		t := now.UTC().Add(time.Duration(delta*TOTPPeriodSeconds) * time.Second)
		expected, err := GenerateTOTPCode(secret, t)
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

// GenerateRecoveryCodes creates N human-readable single-use recovery codes (format XXXX-XXXX)
// and returns both the plaintext codes (shown once) and their salted SHA-256 hashes.
func GenerateRecoveryCodes(count int) (plain []string, hashes []string, err error) {
	if count <= 0 {
		count = 8
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	plain = make([]string, 0, count)
	hashes = make([]string, 0, count)
	buf := make([]byte, 8)
	for i := 0; i < count; i++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		for j := 0; j < 8; j++ {
			if j == 4 {
				b.WriteByte('-')
			}
			b.WriteByte(alphabet[int(buf[j])%len(alphabet)])
		}
		code := b.String()
		plain = append(plain, code)
		hashes = append(hashes, HashRecoveryCode(code))
	}
	return plain, hashes, nil
}

// HashRecoveryCode normalizes a recovery code and returns its hex SHA-256 hash.
func HashRecoveryCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(code), "-", ""), " ", ""))
	sum := sha256.Sum256([]byte("incuscenter-recovery-v1:" + norm))
	return hex.EncodeToString(sum[:])
}
