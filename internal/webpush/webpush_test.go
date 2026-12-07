package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

func mustDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

// receiver is the browser side of a subscription.
type receiver struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newReceiver(t *testing.T) receiver {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return receiver{key: key, auth: auth}
}

func (r receiver) subscription(endpoint string) Subscription {
	return Subscription{
		Endpoint: endpoint,
		P256dh:   b64.EncodeToString(r.key.PublicKey().Bytes()),
		Auth:     b64.EncodeToString(r.auth),
	}
}

// decrypt is the receiver side of RFC 8291, written apart from encrypt.
func (r receiver) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("body has %d bytes, no header", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen {
		t.Fatalf("key id length %d", idLen)
	}
	asPublic := body[21 : 21+idLen]
	record := body[21+idLen:]
	if uint32(len(record)) > rs {
		t.Fatalf("record has %d bytes, record size is %d", len(record), rs)
	}

	peer, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatalf("sender key: %v", err)
	}
	secret, err := r.key.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	prkKey, err := hkdf.Extract(sha256.New, secret, r.auth)
	if err != nil {
		t.Fatal(err)
	}
	info := append([]byte("WebPush: info\x00"), r.key.PublicKey().Bytes()...)
	info = append(info, asPublic...)
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(info), 32)
	if err != nil {
		t.Fatal(err)
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		t.Fatal(err)
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, record, nil)
	if err != nil {
		t.Fatalf("open the record: %v", err)
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("the record does not end with the delimiter 0x02")
	}
	return plain[:len(plain)-1]
}

// TestEncryptRFC8291Vector checks encrypt against the example of RFC 8291 section 5,
// with the intermediate values of appendix A.
func TestEncryptRFC8291Vector(t *testing.T) {
	const (
		plaintext = "When I grow up, I want to be a watermelon"
		asPublic  = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
		asPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
		uaPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
		uaPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
		salt      = "DGv6ra1nlYgDCS1FRnbzlw"
		auth      = "BTBZMqHH6r4Tts7J_aSIgg"
		want      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	)
	ephemeral, err := ecdh.P256().NewPrivateKey(mustDecode(t, asPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := b64.EncodeToString(ephemeral.PublicKey().Bytes()); got != asPublic {
		t.Fatalf("sender public key\n got %s\nwant %s", got, asPublic)
	}
	got, err := encrypt(mustDecode(t, salt), ephemeral, mustDecode(t, uaPublic), mustDecode(t, auth), []byte(plaintext))
	if err != nil {
		t.Fatal(err)
	}
	if b64.EncodeToString(got) != want {
		t.Fatalf("message\n got %s\nwant %s", b64.EncodeToString(got), want)
	}

	// The receiver of the RFC reads it back.
	uaKey, err := ecdh.P256().NewPrivateKey(mustDecode(t, uaPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := b64.EncodeToString(uaKey.PublicKey().Bytes()); got != uaPublic {
		t.Fatalf("receiver public key\n got %s\nwant %s", got, uaPublic)
	}
	r := receiver{key: uaKey, auth: mustDecode(t, auth)}
	if plain := r.decrypt(t, mustDecode(t, want)); string(plain) != plaintext {
		t.Fatalf("decrypted %q", plain)
	}
}

func TestGenerateKeys(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys.Private) != 32 {
		t.Errorf("private key has %d bytes", len(keys.Private))
	}
	if len(keys.Public) != 65 || keys.Public[0] != 0x04 {
		t.Errorf("public key is no uncompressed point: %d bytes", len(keys.Public))
	}
	priv, err := ecdh.P256().NewPrivateKey(keys.Private)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(priv.PublicKey().Bytes(), keys.Public) {
		t.Error("public key does not belong to the private key")
	}
	encoded := keys.PublicKeyBase64()
	if strings.ContainsAny(encoded, "=+/") {
		t.Errorf("PublicKeyBase64 is not unpadded base64url: %s", encoded)
	}
	if decoded := mustDecode(t, encoded); !bytes.Equal(decoded, keys.Public) {
		t.Error("PublicKeyBase64 does not decode to the public key")
	}
	other, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(other.Private, keys.Private) {
		t.Error("two calls gave the same key")
	}
}

// pushService records the one request Send makes.
type pushService struct {
	*httptest.Server
	status int
	reply  string
	header http.Header
	path   string
	method string
	body   []byte
}

func newPushService(t *testing.T, status int, reply string) *pushService {
	t.Helper()
	p := &pushService{status: status, reply: reply}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.header = r.Header.Clone()
		p.path = r.URL.Path
		p.method = r.Method
		p.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(p.status)
		_, _ = io.WriteString(w, p.reply)
	}))
	t.Cleanup(p.Close)
	return p
}

func TestSend(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	service := newPushService(t, http.StatusCreated, "")
	r := newReceiver(t)
	payload := []byte(`{"title":"Argus","body":"A question waits","url":"/inbox"}`)

	before := time.Now()
	err = Send(context.Background(), service.Client(), r.subscription(service.URL+"/push/abc"), keys,
		"mailto:owner@example.com", payload, 90*time.Second)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	if service.method != http.MethodPost || service.path != "/push/abc" {
		t.Errorf("request %s %s", service.method, service.path)
	}
	if got := service.header.Get("Content-Encoding"); got != "aes128gcm" {
		t.Errorf("Content-Encoding %q", got)
	}
	if got := service.header.Get("TTL"); got != "90" {
		t.Errorf("TTL %q", got)
	}
	if len(service.body) != headerSize+len(payload)+1+16 {
		t.Errorf("body has %d bytes", len(service.body))
	}
	if got := r.decrypt(t, service.body); !bytes.Equal(got, payload) {
		t.Errorf("decrypted %q", got)
	}

	// The VAPID header.
	authz := service.header.Get("Authorization")
	rest, ok := strings.CutPrefix(authz, "vapid t=")
	if !ok {
		t.Fatalf("Authorization %q", authz)
	}
	token, k, ok := strings.Cut(rest, ", k=")
	if !ok {
		t.Fatalf("Authorization %q", authz)
	}
	if k != keys.PublicKeyBase64() {
		t.Errorf("k is %q", k)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the token has %d parts", len(parts))
	}
	var header struct{ Typ, Alg string }
	if err := json.Unmarshal(mustDecode(t, parts[0]), &header); err != nil {
		t.Fatal(err)
	}
	if header.Typ != "JWT" || header.Alg != "ES256" {
		t.Errorf("token header %+v", header)
	}
	var claims struct {
		Aud string
		Exp int64
		Sub string
	}
	if err := json.Unmarshal(mustDecode(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Aud != service.URL {
		t.Errorf("aud %q, want the origin %q", claims.Aud, service.URL)
	}
	if claims.Sub != "mailto:owner@example.com" {
		t.Errorf("sub %q", claims.Sub)
	}
	exp := time.Unix(claims.Exp, 0)
	if !exp.After(before) || exp.After(time.Now().Add(12*time.Hour)) {
		t.Errorf("exp %s is not within the next 12 hours", exp)
	}
	sig := mustDecode(t, parts[2])
	if len(sig) != 64 {
		t.Fatalf("the signature has %d bytes, want raw r||s with 64", len(sig))
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), mustDecode(t, k))
	if err != nil {
		t.Fatal(err)
	}
	der, err := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.VerifyASN1(pub, digest[:], der) {
		t.Error("the token signature does not verify")
	}
}

func TestSendFreshSaltAndKey(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	service := newPushService(t, http.StatusCreated, "")
	r := newReceiver(t)
	sub := r.subscription(service.URL)
	var bodies [2][]byte
	for i := range bodies {
		if err := Send(context.Background(), nil, sub, keys, "mailto:owner@example.com", []byte("same"), 0); err != nil {
			t.Fatal(err)
		}
		bodies[i] = service.body
	}
	if bytes.Equal(bodies[0][:16], bodies[1][:16]) {
		t.Error("two messages share the salt")
	}
	if bytes.Equal(bodies[0][21:86], bodies[1][21:86]) {
		t.Error("two messages share the ephemeral key")
	}
}

func TestSendStatus(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	for _, status := range []int{200, 201, 202, 204} {
		service := newPushService(t, status, "")
		if err := Send(context.Background(), nil, r.subscription(service.URL), keys, "mailto:o@example.com", []byte("x"), time.Minute); err != nil {
			t.Errorf("status %d: %v", status, err)
		}
	}
	for _, status := range []int{404, 410} {
		service := newPushService(t, status, "gone")
		err := Send(context.Background(), nil, r.subscription(service.URL), keys, "mailto:o@example.com", []byte("x"), time.Minute)
		if !errors.Is(err, ErrGone) {
			t.Errorf("status %d: %v, want ErrGone", status, err)
		}
	}

	service := newPushService(t, http.StatusForbidden, strings.Repeat("a", 150)+strings.Repeat("b", 150))
	err = Send(context.Background(), nil, r.subscription(service.URL+"/secret-capability"), keys, "mailto:o@example.com", []byte("x"), time.Minute)
	if err == nil || errors.Is(err, ErrGone) {
		t.Fatalf("status 403: %v", err)
	}
	text := err.Error()
	if !strings.Contains(text, "403") || !strings.Contains(text, strings.Repeat("a", 150)) {
		t.Errorf("the error lacks status or body: %s", text)
	}
	if strings.Count(text, "b") > 60 {
		t.Errorf("the error carries the whole body: %s", text)
	}
}

func TestSendRefuses(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	good := r.subscription("https://push.example/abc")

	cases := map[string]struct {
		sub     Subscription
		keys    Keys
		payload []byte
	}{
		"http endpoint":      {Subscription{"http://push.example/abc", good.P256dh, good.Auth}, keys, []byte("x")},
		"http lookalike":     {Subscription{"http://localhost.example/abc", good.P256dh, good.Auth}, keys, []byte("x")},
		"other scheme":       {Subscription{"ftp://127.0.0.1/abc", good.P256dh, good.Auth}, keys, []byte("x")},
		"no url":             {Subscription{"abc", good.P256dh, good.Auth}, keys, []byte("x")},
		"bad p256dh":         {Subscription{good.Endpoint, b64.EncodeToString(make([]byte, 65)), good.Auth}, keys, []byte("x")},
		"p256dh not base64":  {Subscription{good.Endpoint, "***", good.Auth}, keys, []byte("x")},
		"short auth":         {Subscription{good.Endpoint, good.P256dh, b64.EncodeToString(make([]byte, 8))}, keys, []byte("x")},
		"payload too large":  {good, keys, make([]byte, maxPayload+1)},
		"broken private key": {good, Keys{Private: []byte{1, 2, 3}, Public: keys.Public}, []byte("x")},
	}
	// The client fails every request, so a case that gets past the checks is told apart.
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("request sent")
	})}
	for name, c := range cases {
		err := Send(context.Background(), hc, c.sub, c.keys, "mailto:o@example.com", c.payload, time.Minute)
		if err == nil || strings.Contains(err.Error(), "request sent") {
			t.Errorf("%s: %v, want a refusal before the request", name, err)
		}
	}

	// The largest payload and an https endpoint pass the checks.
	err = Send(context.Background(), hc, good, keys, "mailto:o@example.com", make([]byte, maxPayload), time.Minute)
	if err == nil || !strings.Contains(err.Error(), "request sent") {
		t.Errorf("https endpoint: %v, want the request to be sent", err)
	}
	if strings.Contains(err.Error(), "push.example") {
		t.Errorf("the error names the endpoint: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendPaddedSubscriptionKeys(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	service := newPushService(t, http.StatusCreated, "")
	r := newReceiver(t)
	sub := Subscription{
		Endpoint: service.URL,
		P256dh:   base64.URLEncoding.EncodeToString(r.key.PublicKey().Bytes()),
		Auth:     base64.URLEncoding.EncodeToString(r.auth),
	}
	if err := Send(context.Background(), nil, sub, keys, "mailto:o@example.com", []byte("padded"), -time.Second); err != nil {
		t.Fatal(err)
	}
	if got := r.decrypt(t, service.body); string(got) != "padded" {
		t.Errorf("decrypted %q", got)
	}
	if got := service.header.Get("TTL"); got != "0" {
		t.Errorf("TTL %q for a negative duration", got)
	}
}
