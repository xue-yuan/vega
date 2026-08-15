package utils

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const PasswordAuthTTL = 1 * time.Hour

func pwdAuthKey() []byte {
	mac := hmac.New(sha256.New, jwtKey)
	mac.Write([]byte("vega:pwd-auth:v1"))
	return mac.Sum(nil)
}

func pwdAuthSignature(linkID int, exp int64) string {
	mac := hmac.New(sha256.New, pwdAuthKey())
	fmt.Fprintf(mac, "%d.%d", linkID, exp)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func SignPasswordToken(linkID int, ttl time.Duration) (string, error) {
	if len(jwtKey) == 0 {
		return "", ErrJWTNotInitialized
	}

	exp := time.Now().Add(ttl).Unix()
	return fmt.Sprintf("%d.%s", exp, pwdAuthSignature(linkID, exp)), nil
}

func VerifyPasswordToken(linkID int, token string) bool {
	if len(jwtKey) == 0 || token == "" {
		return false
	}

	expStr, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}

	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}

	return hmac.Equal([]byte(pwdAuthSignature(linkID, exp)), []byte(sig))
}

func PasswordAuthCookieName(linkID int) string {
	return fmt.Sprintf("pwd_auth_%d", linkID)
}
