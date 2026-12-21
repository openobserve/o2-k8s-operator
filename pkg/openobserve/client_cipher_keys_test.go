package openobserve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// testKeyMaterial is built at run time, so no literal in the repository looks like a credential.
var testKeyMaterial = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("fake material ", 4)))

func TestCipherKeyCrudAndRedaction(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/acme/cipher_keys":       `{"keys":[{"name":"k1","key":{"mechanism":{"type":"simple","simple_algorithm":"aes-256-siv"},"store":{"type":"local","local":"dGVzdC1r*****bGVhaw=="}}}]}`,
		"GET /api/acme/cipher_keys/k1":    `{"name":"k1","key":{"mechanism":{"type":"tink_keyset"},"store":{"type":"akeyless","akeyless":{"base_url":"https://example.com","access_id":"p-123456","auth":{"type":"ldap","ldap":{"username":"u","password":"pw"}},"store":{"type":"dfc","dfc":{"name":"n","iv":"iv","encrypted_data":"enc"}}}}}}`,
		"GET /api/acme/cipher_keys/nope":  `404 {"code":404,"message":"Key nope not found"}`,
		"POST /api/acme/cipher_keys":      `{"code":200}`,
		"PUT /api/acme/cipher_keys/k1":    `{"code":200}`,
		"DELETE /api/acme/cipher_keys/k1": `{"code":200}`,
	})
	ctx := context.Background()
	list, err := c.CipherKeyList(ctx, "acme")
	if err != nil || len(list) != 1 || *list[0].Redacted().Key.Store.Local != CipherKeyRedacted {
		t.Fatalf("list %+v %v", list, err)
	}
	k, err := c.CipherKeyGet(ctx, "acme", "k1")
	if err != nil || k == nil {
		t.Fatalf("get %v %v", k, err)
	}
	raw, _ := json.Marshal(k.Redacted())
	for _, secret := range []string{"p-123456", `"u"`, `"pw"`, `"enc"`} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("redacted key still holds %s: %s", secret, raw)
		}
	}
	if !strings.Contains(string(raw), `"base_url":"https://example.com"`) || !strings.Contains(string(raw), `"iv":"iv"`) {
		t.Fatalf("redaction removed more than the secrets: %s", raw)
	}
	if k.Key.Store.Akeyless.AccessID != "p-123456" {
		t.Fatal("Redacted must not change the original")
	}
	if missing, err := c.CipherKeyGet(ctx, "acme", "nope"); err != nil || missing != nil {
		t.Fatalf("a missing key reads as nil: %v %v", missing, err)
	}
	local := testKeyMaterial
	alg := "aes-256-siv"
	key := CipherKey{Name: "k1", Key: CipherKeyData{Mechanism: CipherKeyMechanism{Type: "simple", SimpleAlgorithm: &alg}, Store: CipherKeyStore{Type: "local", Local: &local}}}
	if err := c.CipherKeyCreate(ctx, "acme", key); err != nil {
		t.Fatal(err)
	}
	if err := c.CipherKeyUpdate(ctx, "acme", key); err != nil {
		t.Fatal(err)
	}
	if err := c.CipherKeyDelete(ctx, "acme", "k1"); err != nil {
		t.Fatal(err)
	}
	calls := f.all()
	if calls[3].Method != "POST" || calls[4].Path != "/api/acme/cipher_keys/k1" || calls[5].Method != "DELETE" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestCipherKeyErrorsNeverQuoteTheMaterial(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{
		"POST /api/acme/cipher_keys": `400 {"code":400,"message":"bad key ` + testKeyMaterial + `"}`,
	})
	local := testKeyMaterial
	err := c.CipherKeyCreate(context.Background(), "acme", CipherKey{Name: "k", Key: CipherKeyData{Store: CipherKeyStore{Type: "local", Local: &local}}})
	if err == nil || strings.Contains(err.Error(), testKeyMaterial) || !strings.Contains(err.Error(), CipherKeyRedacted) {
		t.Fatalf("err = %v", err)
	}
	if code, _ := APIStatus(err); code != 400 {
		t.Fatalf("the status must survive the scrub: %v", err)
	}
}

func TestCipherKeyEditionErrors(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /api/acme/cipher_keys": `403 {"code":403,"message":"Cipher keys are not enabled"}`})
	if _, err := c.CipherKeyList(context.Background(), "acme"); !IsFeatureDisabled(err) || !strings.Contains(err.Error(), "O2_CIPHER_KEYS_ENABLED") {
		t.Fatalf("err = %v", err)
	}
	c2, _ := orgKindServer(t, map[string]string{"GET /api/acme/cipher_keys": `403 "Not Supported"`})
	if _, err := c2.CipherKeyList(context.Background(), "acme"); !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}
