package server

import (
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func signClaimsForTest(t *testing.T, method jwt.SigningMethod, key any, iss string, aud []string) string {
	t.Helper()
	tok, err := jwt.NewWithClaims(method, jwt.RegisteredClaims{
		Issuer:    iss,
		Audience:  aud,
		Subject:   "ARTEX",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestSignJWTSetsIssuerAndAudience(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	tok, err := signJWT(key)
	if err != nil {
		t.Fatal(err)
	}
	claims, ok := parseSessionJWT(tok, key)
	if !ok {
		t.Fatal("new token rejected")
	}
	if claims.Issuer != jwtIssuer || !slices.Equal(claims.Audience, jwt.ClaimStrings{jwtAudience}) {
		t.Errorf("iss=%q aud=%v, want %q and [%q]", claims.Issuer, claims.Audience, jwtIssuer, jwtAudience)
	}
	if !verifyJWT(tok, key) {
		t.Error("new token rejected by verifyJWT")
	}
}

func TestVerifyJWTClaimsAndLegacyCompatibility(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	s := &Server{jwtKey: key}
	adminKey := adminSigningKey(key, "stored-hash")
	aud := []string{jwtAudience}

	for _, tc := range []struct {
		name   string
		iss    string
		aud    []string
		accept bool
	}{
		{"legacy without iss/aud", "", nil, true},
		{"iss only", jwtIssuer, nil, true},
		{"aud only", "", aud, true},
		{"matching iss and aud list", jwtIssuer, []string{"other", jwtAudience}, true},
		{"wrong iss", "someone-else", aud, false},
		{"wrong aud", jwtIssuer, []string{"artex-basic-auth"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := signClaimsForTest(t, jwt.SigningMethodHS256, key, tc.iss, tc.aud)
			if got := verifyJWT(tok, key); got != tc.accept {
				t.Errorf("verifyJWT=%v want %v", got, tc.accept)
			}
			adminTok := signClaimsForTest(t, jwt.SigningMethodHS256, adminKey, tc.iss, tc.aud)
			if got := s.verifyAdminJWT(adminTok, "stored-hash"); got != tc.accept {
				t.Errorf("verifyAdminJWT=%v want %v", got, tc.accept)
			}
		})
	}
}
