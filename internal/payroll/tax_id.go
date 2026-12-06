package payroll

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"strings"
)

const TaxIDKeyEnvironment = "LINELEDGER_PAYROLL_TAX_ID_KEY"

var (
	ErrTaxIDKeyUnavailable = errors.New("payroll TaxID encryption requires a configured 32-byte key")
	ErrUnreadableTaxID     = errors.New("employee tax ID cannot be decrypted")
)

func payrollTaxIDKey(settingsKeyEnvironment string) ([]byte, error) {
	secret := os.Getenv(TaxIDKeyEnvironment)
	if secret == "" && settingsKeyEnvironment != "" {
		secret = os.Getenv(settingsKeyEnvironment)
	}
	if len(secret) != 32 {
		decoded, err := base64.StdEncoding.DecodeString(secret)
		if err != nil || len(decoded) != 32 {
			return nil, ErrTaxIDKeyUnavailable
		}
		secret = string(decoded)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("lineledger/payroll/tax-id/v2"))
	return mac.Sum(nil), nil
}

func taxIDAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func EncryptTaxID(settingsKeyEnvironment, companyID, contactID, value string) (string, error) {
	key, err := payrollTaxIDKey(settingsKeyEnvironment)
	if err != nil {
		return "", err
	}
	aead, err := taxIDAEAD(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(value), []byte(companyID+"/"+contactID))
	return "v2:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func DecryptTaxID(settingsKeyEnvironment, companyID, contactID, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if !strings.HasPrefix(sealed, "v2:") {
		return "", ErrUnreadableTaxID
	}
	key, err := payrollTaxIDKey(settingsKeyEnvironment)
	if err != nil {
		return "", err
	}
	return openTaxID(key, companyID+"/"+contactID, strings.TrimPrefix(sealed, "v2:"))
}

func openTaxID(key []byte, scope, encoded string) (string, error) {
	aead, err := taxIDAEAD(key)
	if err != nil {
		return "", err
	}
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(sealed) < aead.NonceSize() {
		return "", ErrUnreadableTaxID
	}
	plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], []byte(scope))
	if err != nil {
		return "", ErrUnreadableTaxID
	}
	return string(plain), nil
}
