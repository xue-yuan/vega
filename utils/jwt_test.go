package utils

import "testing"

func TestJWTRequiresInitialization(t *testing.T) {
	jwtKey = nil

	if _, err := GenerateJWT("u", "e", "n"); err != ErrJWTNotInitialized {
		t.Errorf("Expected ErrJWTNotInitialized, got %v", err)
	}
	if _, err := ValidateJWT("whatever"); err != ErrJWTNotInitialized {
		t.Errorf("Expected ErrJWTNotInitialized, got %v", err)
	}
}

func TestInitJWTRejectsMissingOrWeakSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", "")
	if err := InitJWT(); err == nil {
		t.Error("Expected an error when JWT_SECRET is unset")
	}

	t.Setenv("JWT_SECRET", "too-short")
	if err := InitJWT(); err == nil {
		t.Error("Expected an error when JWT_SECRET is too short")
	}
}

func TestJWTGenerationAndValidation(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-that-is-long-enough-to-pass")
	if err := InitJWT(); err != nil {
		t.Fatalf("Failed to initialize JWT: %v", err)
	}

	userID := "google-sub-12345"
	email := "user@example.com"
	name := "Test User"

	token, err := GenerateJWT(userID, email, name)
	if err != nil {
		t.Fatalf("Failed to generate JWT: %v", err)
	}

	if token == "" {
		t.Fatal("Generated token is empty")
	}

	claims, err := ValidateJWT(token)
	if err != nil {
		t.Fatalf("Failed to validate JWT: %v", err)
	}

	if claims.UserID != userID {
		t.Errorf("Expected UserID %s, got %s", userID, claims.UserID)
	}

	if claims.Email != email {
		t.Errorf("Expected Email %s, got %s", email, claims.Email)
	}

	if claims.Name != name {
		t.Errorf("Expected Name %s, got %s", name, claims.Name)
	}
}
