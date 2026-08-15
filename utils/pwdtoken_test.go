package utils

import (
	"testing"
	"time"
)

func initTestJWT(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-that-is-long-enough-to-pass")
	if err := InitJWT(); err != nil {
		t.Fatalf("Failed to initialize JWT: %v", err)
	}
}

func TestPasswordTokenRoundTrip(t *testing.T) {
	initTestJWT(t)

	token, err := SignPasswordToken(42, PasswordAuthTTL)
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	if !VerifyPasswordToken(42, token) {
		t.Error("Expected freshly signed token to verify")
	}
}

func TestPasswordTokenRejectsForgeries(t *testing.T) {
	initTestJWT(t)

	token, err := SignPasswordToken(42, PasswordAuthTTL)
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	cases := map[string]struct {
		linkID int
		token  string
	}{
		"legacy fixed value": {42, "authorized"},
		"empty":              {42, ""},
		"other link's token": {43, token},
		"tampered signature": {42, token[:len(token)-1] + "X"},
		"no separator":       {42, "garbage"},
		"unsigned expiry":    {42, "99999999999."},
	}

	for name, tc := range cases {
		if VerifyPasswordToken(tc.linkID, tc.token) {
			t.Errorf("%s: expected token to be rejected", name)
		}
	}
}

func TestPasswordTokenExpires(t *testing.T) {
	initTestJWT(t)

	token, err := SignPasswordToken(42, -1*time.Minute)
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	if VerifyPasswordToken(42, token) {
		t.Error("Expected expired token to be rejected")
	}
}

func TestPasswordTokenRequiresInitialization(t *testing.T) {
	initTestJWT(t)

	token, err := SignPasswordToken(42, PasswordAuthTTL)
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	jwtKey = nil
	defer initTestJWT(t)

	if _, err := SignPasswordToken(42, PasswordAuthTTL); err != ErrJWTNotInitialized {
		t.Errorf("Expected ErrJWTNotInitialized, got %v", err)
	}
	if VerifyPasswordToken(42, token) {
		t.Error("Expected verification to fail without a signing key")
	}
}
