package openobserve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// CipherKeyRedacted replaces every secret value of a cipher key in what the CLI shows; the server's own mask keeps part of the value.
const CipherKeyRedacted = "[redacted]"

// cipherOffHint names the server setting whose default, false, makes the cipher key routes answer 403.
const cipherOffHint = "O2_CIPHER_KEYS_ENABLED is false"

// cipherKeyFeature tells the 404 of a missing key from a server without cipher keys, and names the setting that switches them off.
var cipherKeyFeature = enterpriseFeature{
	name:        "Cipher key management",
	ownNotFound: isCipherKeyNotFoundBody,
	disabled:    map[string]string{"Cipher keys are not enabled": cipherOffHint},
}

// CipherKeyMechanism is how the key material is used: simple with an algorithm, or tink_keyset.
type CipherKeyMechanism struct {
	Type            string  `json:"type"`
	SimpleAlgorithm *string `json:"simple_algorithm,omitempty"`
}

// CipherKeyLdap is LDAP authentication to Akeyless.
type CipherKeyLdap struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// CipherKeyAkeylessAuth is how OpenObserve authenticates to Akeyless.
type CipherKeyAkeylessAuth struct {
	Type      string         `json:"type"`
	AccessKey *string        `json:"access_key,omitempty"`
	Ldap      *CipherKeyLdap `json:"ldap,omitempty"`
}

// CipherKeyAkeylessDfc is an Akeyless DFC-encrypted key.
type CipherKeyAkeylessDfc struct {
	Name          string `json:"name"`
	IV            string `json:"iv"`
	EncryptedData string `json:"encrypted_data"`
}

// CipherKeyAkeylessStore is where in Akeyless the key lives.
type CipherKeyAkeylessStore struct {
	Type         string                `json:"type"`
	StaticSecret *string               `json:"static_secret,omitempty"`
	Dfc          *CipherKeyAkeylessDfc `json:"dfc,omitempty"`
}

// CipherKeyAkeyless is an Akeyless-backed key store.
type CipherKeyAkeyless struct {
	BaseURL  string                 `json:"base_url"`
	AccessID string                 `json:"access_id"`
	Auth     CipherKeyAkeylessAuth  `json:"auth"`
	Store    CipherKeyAkeylessStore `json:"store"`
}

// CipherKeyStore is where the key material comes from: local, inline, or akeyless.
type CipherKeyStore struct {
	Type     string             `json:"type"`
	Local    *string            `json:"local,omitempty"`
	Akeyless *CipherKeyAkeyless `json:"akeyless,omitempty"`
}

// CipherKeyData is a key's definition.
type CipherKeyData struct {
	Mechanism CipherKeyMechanism `json:"mechanism"`
	Store     CipherKeyStore     `json:"store"`
}

// CipherKey is a cipher key as read, with the server's partial mask, and the body of a create or update.
type CipherKey struct {
	Name string        `json:"name"`
	Key  CipherKeyData `json:"key"`
}

// Redacted returns a copy with every secret value replaced by CipherKeyRedacted, so nothing of it can be shown.
func (k CipherKey) Redacted() CipherKey {
	out := k
	redact := func(p *string) *string {
		if p == nil || *p == "" {
			return p
		}
		r := CipherKeyRedacted
		return &r
	}
	out.Key.Store.Local = redact(k.Key.Store.Local)
	if a := k.Key.Store.Akeyless; a != nil {
		c := *a
		c.AccessID = *redact(&c.AccessID)
		c.Auth.AccessKey = redact(c.Auth.AccessKey)
		if c.Auth.Ldap != nil {
			c.Auth.Ldap = &CipherKeyLdap{Username: *redact(&c.Auth.Ldap.Username), Password: *redact(&c.Auth.Ldap.Password)}
		}
		if c.Store.Dfc != nil {
			dfc := *c.Store.Dfc
			dfc.EncryptedData = *redact(&dfc.EncryptedData)
			c.Store.Dfc = &dfc
		}
		out.Key.Store.Akeyless = &c
	}
	return out
}

// secrets are the non-empty secret values of k, which no error message may quote.
func (k CipherKey) secrets() []string {
	var out []string
	add := func(p *string) {
		if p != nil && *p != "" {
			out = append(out, *p)
		}
	}
	add(k.Key.Store.Local)
	if a := k.Key.Store.Akeyless; a != nil {
		add(&a.AccessID)
		add(a.Auth.AccessKey)
		if a.Auth.Ldap != nil {
			add(&a.Auth.Ldap.Username)
			add(&a.Auth.Ldap.Password)
		}
		if a.Store.Dfc != nil {
			add(&a.Store.Dfc.EncryptedData)
		}
	}
	return out
}

// CipherKeyList lists the organization's cipher keys, with their secrets as the server masks them.
func (c *Client) CipherKeyList(ctx context.Context, org string) ([]CipherKey, error) {
	var out struct {
		Keys []CipherKey `json:"keys"`
	}
	if err := c.getJSON(ctx, cipherKeyURL(c.BaseURL, org, ""), &out); err != nil {
		return nil, fmt.Errorf("failed to list cipher keys: %w", c.classify(ctx, cipherKeyFeature, err))
	}
	return out.Keys, nil
}

// CipherKeyGet reads one key, or returns nil when the organization has none of that name.
func (c *Client) CipherKeyGet(ctx context.Context, org, name string) (*CipherKey, error) {
	var out CipherKey
	if err := c.getJSON(ctx, cipherKeyURL(c.BaseURL, org, name), &out); err != nil {
		if err = c.missingOr(ctx, cipherKeyFeature, "cipher key "+name, err); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if out.Name == "" {
		return nil, nil
	}
	return &out, nil
}

// CipherKeyCreate creates a key; the server first checks it can encrypt with it, so bad material is refused with 400.
func (c *Client) CipherKeyCreate(ctx context.Context, org string, k CipherKey) error {
	if _, err := c.sendJSON(ctx, http.MethodPost, cipherKeyURL(c.BaseURL, org, ""), k); err != nil {
		return scrubbed(fmt.Errorf("failed to create cipher key %s: %w", k.Name, c.classify(ctx, cipherKeyFeature, err)), k.secrets())
	}
	return nil
}

// CipherKeyUpdate replaces a key's definition; a masked value sent back keeps the stored secret.
func (c *Client) CipherKeyUpdate(ctx context.Context, org string, k CipherKey) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, cipherKeyURL(c.BaseURL, org, k.Name), k); err != nil {
		return scrubbed(fmt.Errorf("failed to update cipher key %s: %w", k.Name, c.classify(ctx, cipherKeyFeature, err)), k.secrets())
	}
	return nil
}

// CipherKeyDelete deletes a key; the server answers success for a key that does not exist.
func (c *Client) CipherKeyDelete(ctx context.Context, org, name string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, cipherKeyURL(c.BaseURL, org, name)); err != nil {
		return fmt.Errorf("failed to delete cipher key %s: %w", name, c.classify(ctx, cipherKeyFeature, err))
	}
	return nil
}

func isCipherKeyNotFoundBody(body string) bool {
	m := jsonMessage(body)
	return strings.HasPrefix(m, "Key ") && strings.HasSuffix(m, " not found")
}

// scrubbed returns err with every secret replaced, keeping its type when no secret appears in it.
func scrubbed(err error, secrets []string) error {
	msg := err.Error()
	clean := msg
	for _, s := range secrets {
		clean = strings.ReplaceAll(clean, s, CipherKeyRedacted)
	}
	if clean == msg {
		return err
	}
	return errors.New(clean)
}

func cipherKeyURL(base, org, name string) string {
	if name == "" {
		return orgURL(base, org, false, "/cipher_keys")
	}
	return orgURL(base, org, false, "/cipher_keys/"+neturl.PathEscape(name))
}
