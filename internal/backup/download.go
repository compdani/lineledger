package backup

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func downloadCapability(rec *core.Record, expires int64) string {
	h := hmac.New(sha256.New, []byte(rec.GetString("capability")))
	fmt.Fprintf(h, "%s:%s:%d", rec.GetString("company"), rec.Id, expires)
	return hex.EncodeToString(h.Sum(nil))
}
