package auth

import (
	"strings"
	"testing"
	"time"
)

func TestTOTPRFC6238Vectors(t *testing.T) {
	// RFC 6238 Appendix B SHA1 test secret: "12345678901234567890" -> Base32 "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, tc := range cases {
		got, err := GenerateTOTPCode(secret, time.Unix(tc.unix, 0).UTC())
		if err != nil {
			t.Fatalf("GenerateTOTPCode(%d): %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("unix=%d: got %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestTOTPVerifyWithSkewAndRecoveryCodes(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	uri := BuildOTPAuthURI("IncusCenter", "admin", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/IncusCenter:admin?") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("unexpected otpauth uri: %s", uri)
	}

	now := time.Now().UTC()
	codeNow, err := GenerateTOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyTOTPCode(secret, codeNow, now) {
		t.Fatal("expected current code to verify")
	}
	// Previous 30s step should also verify (clock skew tolerance).
	codePrev, _ := GenerateTOTPCode(secret, now.Add(-30*time.Second))
	if !VerifyTOTPCode(secret, codePrev, now) {
		t.Fatal("expected -30s skewed code to verify")
	}
	// 120s old code must fail.
	codeOld, _ := GenerateTOTPCode(secret, now.Add(-120*time.Second))
	if VerifyTOTPCode(secret, codeOld, now) {
		t.Fatal("expected -120s code to fail")
	}

	plain, hashes, err := GenerateRecoveryCodes(8)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != 8 || len(hashes) != 8 {
		t.Fatalf("expected 8 recovery codes, got %d/%d", len(plain), len(hashes))
	}
	// Hyphen/case insensitive matching.
	if HashRecoveryCode(strings.ToLower(strings.ReplaceAll(plain[0], "-", ""))) != hashes[0] {
		t.Fatal("recovery code hash mismatch on normalized input")
	}
}
