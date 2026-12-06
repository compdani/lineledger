package backup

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

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/payroll"
)

const wrappingKeyEnv = "LINELEDGER_BACKUP_ENCRYPTION_KEY"
const wrappedPrefix = "aes256gcm:v1:"

type sealedFields struct {
	app  core.App
	keys []cipher.AEAD
}

func newSealedFields(app core.App) (*sealedFields, error) {
	f := &sealedFields{app: app}
	if configured := os.Getenv(wrappingKeyEnv); configured != "" {
		secret, err := base64.StdEncoding.DecodeString(configured)
		if err != nil || len(secret) != 32 {
			return nil, errors.New(wrappingKeyEnv + " must be a base64-encoded 32-byte key")
		}
		if err := f.addKey(secret); err != nil {
			return nil, err
		}
	}
	local, err := signingKey(app.DataDir())
	if err != nil {
		return nil, err
	}
	if err := f.addKey(local.Seed()); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *sealedFields) addKey(secret []byte) error {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("lineledger/pocketbase/company-bundle/sealed-fields/v1"))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	f.keys = append(f.keys, aead)
	return nil
}

func sealedColumn(table string) string {
	switch table {
	case "companies", "contacts":
		return "tax_number"
	case "employee_payroll_profiles":
		return "tax_id_encrypted"
	default:
		return ""
	}
}

func sealedScope(table, company, rowID string) []byte {
	return []byte(table + "/" + company + "/" + rowID + "/" + sealedColumn(table))
}

func (f *sealedFields) seal(table, company string, r row) error {
	column := sealedColumn(table)
	plain := asString(r[column])
	if plain == "" {
		return nil
	}
	if table == "employee_payroll_profiles" {
		var err error
		plain, err = payroll.DecryptTaxID(f.app.EncryptionEnv(), company, asString(r["contact"]), plain)
		if err != nil {
			return errors.New("source payroll tax ID cannot be decrypted")
		}
	}
	aead := f.keys[0]
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	data := aead.Seal(nonce, nonce, []byte(plain), sealedScope(table, company, asString(r["id"])))
	r[column] = wrappedPrefix + base64.RawStdEncoding.EncodeToString(data)
	return nil
}

func (f *sealedFields) unseal(table, oldCompany, oldID, newCompany string, r row) error {
	column := sealedColumn(table)
	value := asString(r[column])
	if value == "" {
		return nil
	}
	if !strings.HasPrefix(value, wrappedPrefix) {
		return errors.New("backup tax identifiers must be encrypted")
	}
	sealed, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(value, wrappedPrefix))
	if err != nil {
		return errors.New("invalid encrypted tax identifier")
	}
	scope := sealedScope(table, oldCompany, oldID)
	for _, aead := range f.keys {
		if len(sealed) < aead.NonceSize()+aead.Overhead() {
			break
		}
		plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], scope)
		if err != nil {
			continue
		}
		if table == "employee_payroll_profiles" {
			r[column], err = payroll.EncryptTaxID(f.app.EncryptionEnv(), newCompany, asString(r["contact"]), string(plain))
			clear(plain)
			return err
		}
		r[column] = string(plain)
		clear(plain)
		return nil
	}
	return errors.New("backup tax identifier could not be opened with this installation's backup encryption key")
}
