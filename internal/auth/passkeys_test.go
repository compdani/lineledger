package auth_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/fxamacker/cbor/v2"

	"github.com/compdani/lineledger/internal/auth"
)

var b64url = base64.RawURLEncoding

// softAuthenticator is a minimal WebAuthn authenticator (from the fork's own
// tests) that drives PocketBase's real server-side verification.
type softAuthenticator struct {
	t            testing.TB
	key          *ecdsa.PrivateKey
	credentialID []byte
	userHandle   []byte
	signCount    uint32
}

func newSoftAuthenticator(t testing.TB) *softAuthenticator {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &softAuthenticator{t: t, key: key, credentialID: id}
}

func (a *softAuthenticator) clientData(kind, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": testAppURL, "crossOrigin": false})
	return raw
}

func (a *softAuthenticator) authData(flags byte, attested bool) []byte {
	rpHash := sha256.Sum256([]byte("ledger.example.test"))
	data := append([]byte{}, rpHash[:]...)
	data = append(data, flags)
	counter := make([]byte, 4)
	binary.BigEndian.PutUint32(counter, a.signCount)
	data = append(data, counter...)
	if attested {
		data = append(data, make([]byte, 16)...)
		idLen := make([]byte, 2)
		binary.BigEndian.PutUint16(idLen, uint16(len(a.credentialID)))
		data = append(data, idLen...)
		data = append(data, a.credentialID...)
		x, y := make([]byte, 32), make([]byte, 32)
		a.key.PublicKey.X.FillBytes(x)
		a.key.PublicKey.Y.FillBytes(y)
		coseKey, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		if err != nil {
			a.t.Fatal(err)
		}
		data = append(data, coseKey...)
	}
	return data
}

func (a *softAuthenticator) create(options map[string]any) map[string]any {
	publicKey := options["publicKey"].(map[string]any)
	handle, err := b64url.DecodeString(publicKey["user"].(map[string]any)["id"].(string))
	if err != nil {
		a.t.Fatal(err)
	}
	a.userHandle = handle
	attObj, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": a.authData(0x45, true)})
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64url.EncodeToString(a.credentialID), "rawId": b64url.EncodeToString(a.credentialID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64url.EncodeToString(a.clientData("webauthn.create", publicKey["challenge"].(string))),
			"attestationObject": b64url.EncodeToString(attObj),
		},
	}
}

func (a *softAuthenticator) get(options map[string]any) map[string]any {
	publicKey := options["publicKey"].(map[string]any)
	a.signCount++
	authData := a.authData(0x05, false)
	clientData := a.clientData("webauthn.get", publicKey["challenge"].(string))
	clientHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, authData...), clientHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64url.EncodeToString(a.credentialID), "rawId": b64url.EncodeToString(a.credentialID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64url.EncodeToString(clientData),
			"authenticatorData": b64url.EncodeToString(authData),
			"signature":         b64url.EncodeToString(signature),
			"userHandle":        b64url.EncodeToString(a.userHandle),
		},
	}
}

func (e *testEnv) registerPasskey(token string) (*softAuthenticator, httpRes) {
	e.t.Helper()
	begin := e.do(http.MethodPost, "/api/collections/users/request-passkey-registration", map[string]any{}, token)
	if begin.status != http.StatusOK {
		return nil, begin
	}
	body := begin.json(e.t)
	authenticator := newSoftAuthenticator(e.t)
	credential := authenticator.create(body["options"].(map[string]any))
	return authenticator, e.do(http.MethodPost, "/api/collections/users/confirm-passkey-registration", map[string]any{
		"sessionId": body["sessionId"], "name": "Test laptop", "credential": credential,
	}, token)
}

func (e *testEnv) passkeySignIn(a *softAuthenticator) httpRes {
	e.t.Helper()
	begin := e.do(http.MethodPost, "/api/collections/users/request-passkey", map[string]any{}, "")
	expectStatus(e.t, begin, http.StatusOK, "request passkey challenge")
	body := begin.json(e.t)
	return e.do(http.MethodPost, "/api/collections/users/auth-with-passkey", map[string]any{
		"sessionId": body["sessionId"], "credential": a.get(body["options"].(map[string]any)),
	}, "")
}

func TestStaffPasskeySkipsTheEmailedCodeOnly(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("passkey@example.test", true, true)
	token := env.signInStaff(user.Email(), testStaffPass, nil)

	authenticator, res := env.registerPasskey(token)
	expectStatus(t, res, http.StatusOK, "a fresh full sign-in adds a passkey")
	if env.latestSecurityEvent(auth.EventPasskeyAdded) == nil {
		t.Fatal("adding a passkey was not logged")
	}

	res = env.passkeySignIn(authenticator)
	expectStatus(t, res, http.StatusOK, "passkey alone signs in")
	body := res.json(t)
	passkeyToken, _ := body["token"].(string)
	if passkeyToken == "" || body["mfaId"] != nil {
		t.Fatalf("passkey sign-in response = %s", res.body)
	}
	if _, err := auth.RequireTwoFactorConfirmed(env.app, passkeyToken, time.Now()); err != nil {
		t.Fatalf("a passkey session should start with its step-up confirmed: %v", err)
	}
	var sessions int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM staff_sessions WHERE user = {:user}").
		Bind(dbx.Params{"user": user.Id}).Row(&sessions); err != nil || sessions != 2 {
		t.Fatalf("staff sessions = %d, %v; want the code sign-in and the passkey sign-in", sessions, err)
	}
	if _, err := auth.RequireTwoFactorConfirmed(env.app, token, time.Now()); !errors.Is(err, auth.ErrTwoFactorRequired) {
		t.Fatalf("a password + code session has no step-up yet: %v", err)
	}

	// A password still needs the emailed code.
	if mfaID := env.startStaffPasswordMFA(user.Email(), testStaffPass); mfaID == "" {
		t.Fatal("password sign-in did not ask for the second factor")
	}

	// A disabled account cannot use its passkey.
	user.Set("disabled_at", types.NowDateTime())
	if err := env.app.Save(user); err != nil {
		t.Fatal(err)
	}
	if res := env.passkeySignIn(authenticator); res.status == http.StatusOK {
		t.Fatalf("disabled account signed in with its passkey: %s", res.body)
	}
}

func TestStaffPasskeyEnrollmentNeedsAFreshSignInOrStepUp(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("stale@example.test", true, true)
	token := env.signInStaff(user.Email(), testStaffPass, nil)
	old := time.Now().UTC().Add(-auth.PasskeyEnrollmentWindow - time.Minute).Format(types.DefaultDateLayout)
	if _, err := env.app.DB().NewQuery("UPDATE staff_sessions SET created = {:old} WHERE user = {:user}").
		Bind(dbx.Params{"old": old, "user": user.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	_, res := env.registerPasskey(token)
	expectStatus(t, res, http.StatusForbidden, "an old session cannot plant a passkey")

	if err := auth.RecordStaffTwoFactorConfirmed(env.app, user, token, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, res = env.registerPasskey(token)
	expectStatus(t, res, http.StatusOK, "a confirmed step-up allows a passkey")
}

func TestStaffStepUpWithPasskey(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("stepup@example.test", true, true)
	other := env.createStaff("other@example.test", true, true)
	token := env.signInStaff(user.Email(), testStaffPass, nil)
	otherToken := env.signInStaff(other.Email(), testStaffPass, nil)
	mine, res := env.registerPasskey(token)
	expectStatus(t, res, http.StatusOK, "register own passkey")
	theirs, res := env.registerPasskey(otherToken)
	expectStatus(t, res, http.StatusOK, "register other passkey")

	theirToken, _ := env.passkeySignIn(theirs).json(t)["token"].(string)
	if err := auth.ConfirmStaffTwoFactorWithPasskey(env.app, user, token, theirToken); !errors.Is(err, auth.ErrTwoFactorInvalid) {
		t.Fatalf("another person's passkey confirmed the step-up: %v", err)
	}
	if err := auth.ConfirmStaffTwoFactorWithPasskey(env.app, user, token, token); !errors.Is(err, auth.ErrTwoFactorInvalid) {
		t.Fatalf("the session's own token confirmed the step-up: %v", err)
	}

	passkeyToken, _ := env.passkeySignIn(mine).json(t)["token"].(string)
	if err := auth.ConfirmStaffTwoFactorWithPasskey(env.app, user, token, passkeyToken); err != nil {
		t.Fatalf("passkey step-up: %v", err)
	}
	if _, err := auth.RequireTwoFactorConfirmed(env.app, token, time.Now()); err != nil {
		t.Fatalf("step-up not recorded on the caller's session: %v", err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+user.Id, nil, passkeyToken),
		http.StatusUnauthorized, "the spent passkey session is signed out")
	if err := auth.ConfirmStaffTwoFactorWithPasskey(env.app, user, otherToken, passkeyToken); !errors.Is(err, auth.ErrTwoFactorInvalid) {
		t.Fatalf("a spent passkey session was reused: %v", err)
	}
}
