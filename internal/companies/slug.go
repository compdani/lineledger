package companies

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"golang.org/x/text/unicode/norm"
)

// reservedCompanyNames mirrors app/Rules/CompanyName.php. The comparison is on
// the trimmed lower-case display name, not the generated slug. The literal
// route prefixes from the Laravel app are kept, plus the Vue routes that would
// collide with a company slug.
var reservedCompanyNames = map[string]struct{}{
	"300": {}, "302": {}, "400": {}, "401": {}, "402": {}, "403": {}, "404": {},
	"405": {}, "406": {}, "407": {}, "408": {}, "409": {}, "410": {}, "411": {},
	"412": {}, "413": {}, "414": {}, "415": {}, "416": {}, "417": {}, "418": {},
	"419": {}, "420": {}, "421": {}, "422": {}, "423": {}, "424": {}, "425": {},
	"426": {}, "427": {}, "428": {}, "429": {}, "430": {}, "431": {}, "500": {},
	"501": {}, "502": {}, "503": {}, "504": {}, "505": {}, "506": {}, "507": {},
	"508": {}, "509": {}, "510": {}, "511": {}, "693": {}, "694": {}, "695": {},
	"900": {}, "about": {}, "account": {}, "accounts": {}, "admin": {}, "api": {},
	"app": {}, "apps": {}, "auth": {}, "banking": {}, "billing": {}, "bills": {},
	"cash": {}, "cheques": {}, "checks": {}, "companies": {}, "company": {},
	"contact": {}, "customer": {}, "customers": {}, "dashboard": {}, "deposits": {},
	"docs": {}, "documentation": {}, "employees": {}, "expenses": {}, "help": {},
	"home": {}, "inbox": {}, "index": {}, "invitations": {}, "invoice": {},
	"invoices": {}, "journal": {}, "journals": {}, "ledger": {}, "login": {},
	"logout": {}, "mail": {}, "members": {}, "new": {}, "oauth": {}, "payable": {},
	"payments": {}, "preferences": {}, "pricing": {}, "profile": {}, "reconcile": {},
	"register": {}, "reimbursements": {}, "reports": {}, "search": {}, "security": {},
	"sessions": {}, "settings": {}, "sign-in": {}, "sign-up": {}, "signin": {},
	"signup": {}, "status": {}, "support": {}, "tax": {}, "taxes": {},
	"transactions": {}, "two-factor": {}, "user": {}, "users": {}, "vendor": {},
	"vendors": {}, "verify": {}, "webhooks": {}, "www": {},
	// Vue-only route prefixes that would shadow or confuse company entry URLs.
	"welcome": {}, "forgot-password": {}, "legal": {}, "pay": {}, "my-pay": {},
	"edit-locks": {},
}

// IsReservedCompanyName reports whether the Laravel CompanyName rule rejects
// this display name.
func IsReservedCompanyName(name string) bool {
	_, reserved := reservedCompanyNames[strings.ToLower(strings.TrimSpace(name))]
	return reserved
}

// Slugify is Illuminate\Support\Str::slug($name) for English names. Latin
// diacritics are decomposed and removed, common ligatures are expanded, and any
// remaining run of non-alphanumeric characters becomes one hyphen.
func Slugify(name string) string {
	value := strings.ToLower(strings.ReplaceAll(name, "@", " at "))
	value = norm.NFD.String(value)

	var b strings.Builder
	b.Grow(len(value))
	separator := false
	appendSeparator := func() {
		if b.Len() > 0 {
			separator = true
		}
	}
	for _, r := range value {
		if r == '\u0301' || unicode.Is(unicode.Mn, r) {
			continue
		}
		if r < unicode.MaxASCII {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
				if separator {
					b.WriteByte('-')
					separator = false
				}
				b.WriteRune(r)
			default:
				appendSeparator()
			}
			continue
		}
		if replacement, ok := slugReplacements[r]; ok {
			if replacement == "" {
				appendSeparator()
				continue
			}
			if separator {
				b.WriteByte('-')
				separator = false
			}
			b.WriteString(replacement)
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			// Non-Latin scripts have no Laravel English transliteration here;
			// keep the slug conservative rather than emitting raw bytes.
			appendSeparator()
			continue
		}
		appendSeparator()
	}
	return strings.Trim(b.String(), "-")
}

var slugReplacements = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'đ': "d", 'ð': "d",
	'þ': "th", 'ł': "l", 'ħ': "h", 'ı': "i", 'ŧ': "t", 'ŋ': "n",
	'ſ': "s", 'ƒ': "f", 'ĳ': "ij", 'ĸ': "k", 'ŀ': "l",
}

// UniqueSlug is GeneratesUniqueCompanySlugs::generateUniqueCompanySlug(). The
// suffix is one greater than the largest existing numeric suffix, including
// soft-deleted companies. excludeID omits the company being renamed.
func UniqueSlug(app core.App, name, excludeID string) (string, error) {
	base := Slugify(name)
	if base == "" {
		return "", errors.New("the company name must contain at least one letter or number")
	}
	// companies.slug is capped at 120 characters; leave room for a numeric
	// suffix. Trim whole words so the cleaned slug never ends in a separator.
	if len(base) > 110 {
		base = strings.TrimRight(base[:110], "-")
	}
	rows, err := app.FindRecordsByFilter(
		"companies",
		"slug = {:base} || slug ~ {:prefix}",
		"",
		0,
		0,
		dbx.Params{"base": base, "prefix": base + "-%"},
	)
	if err != nil {
		return "", fmt.Errorf("list company slugs: %w", err)
	}
	maxSuffix := -1
	for _, row := range rows {
		if excludeID != "" && row.Id == excludeID {
			continue
		}
		suffix, ok := slugSuffix(base, row.GetString("slug"))
		if !ok {
			continue
		}
		if suffix > maxSuffix {
			maxSuffix = suffix
		}
	}
	if maxSuffix < 0 {
		return base, nil
	}
	return base + "-" + strconv.Itoa(maxSuffix+1), nil
}

func slugSuffix(base, slug string) (int, bool) {
	if slug == base {
		return 0, true
	}
	prefix := base + "-"
	if !strings.HasPrefix(slug, prefix) {
		return 0, false
	}
	digits := slug[len(prefix):]
	if digits == "" || len(digits) > 9 {
		return 0, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	suffix, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	return suffix, true
}
