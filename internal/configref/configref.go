// Package configref resolves a resource's configRef to its Config and builds the OpenObserve client for it,
// enforcing the namespace grant, the operator's endpoint allowlist and its transport policy in one place.
package configref

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// Environment variables that set the operator-wide endpoint policy.
const (
	EnvAllowedEndpoints = "O2_ALLOWED_ENDPOINTS"
	EnvAllowInsecure    = "O2_ALLOW_INSECURE_ENDPOINTS"
	EnvAllowAny         = "O2_ALLOW_ANY_ENDPOINT"
	defaultCAKey        = "ca.crt"
)

var (
	// ErrNotPermitted marks a configRef to a Config that does not grant the referring namespace.
	ErrNotPermitted = errors.New("config not permitted for this namespace")
	// ErrEndpointRefused marks a Config endpoint the operator's policy refuses.
	ErrEndpointRefused = errors.New("endpoint refused by operator policy")
	// ErrUnresolvedCredentials marks a credentials Secret that still holds the placeholder of an o2 export.
	ErrUnresolvedCredentials = errors.New("still holds " + openobserve.SecretPlaceholder + " from o2 export")
	// ErrEmptyCredentials marks a credentials Secret whose username, password or token is present but empty.
	ErrEmptyCredentials = errors.New("empty")
	// ErrConfigNotFound marks a configRef whose Config does not exist.
	ErrConfigNotFound = errors.New("config not found")
	// ErrUnreadable marks a Config or credentials Secret that exists, or may, but could not be read.
	ErrUnreadable = errors.New("config or secret could not be read")
	// ErrSecretNotFound marks a Config whose credentials or CA bundle Secret does not exist.
	ErrSecretNotFound = errors.New("secret not found")
)

// markedError keeps an error's text and chain and also matches mark with errors.Is.
type markedError struct {
	error
	mark error
}

func (e *markedError) Unwrap() error { return e.error }

func (e *markedError) Is(target error) bool { return target == e.mark }

// Policy is the operator-wide endpoint policy, set by the operator's administrator.
type Policy struct {
	// AllowedEndpoints are URL prefixes a Config endpoint must match; empty refuses every endpoint.
	AllowedEndpoints []string
	// AllowAny accepts any endpoint, the explicit opt-out from the allowlist.
	AllowAny bool
	// AllowInsecure permits http:// endpoints and tlsVerify: false.
	AllowInsecure bool
}

// PolicyFromEnv reads the policy from O2_ALLOWED_ENDPOINTS, O2_ALLOW_ANY_ENDPOINT and O2_ALLOW_INSECURE_ENDPOINTS
func PolicyFromEnv() Policy {
	var p Policy
	for _, prefix := range strings.Split(os.Getenv(EnvAllowedEndpoints), ",") {
		if prefix = strings.TrimSpace(prefix); prefix != "" {
			p.AllowedEndpoints = append(p.AllowedEndpoints, prefix)
		}
	}
	p.AllowInsecure = strings.EqualFold(strings.TrimSpace(os.Getenv(EnvAllowInsecure)), "true")
	p.AllowAny = strings.EqualFold(strings.TrimSpace(os.Getenv(EnvAllowAny)), "true")
	return p
}

// Check returns an ErrEndpointRefused error when the policy refuses endpoint or its TLS setting
func (p Policy) Check(endpoint string, tlsVerify bool) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%w: the endpoint is not an http(s) URL", ErrEndpointRefused)
	}
	// Credentials in the URL would reach status, conditions and logs wherever the endpoint is shown.
	if u.User != nil {
		return fmt.Errorf("%w: the endpoint holds a user name or password; put credentials in credentialsSecretRef "+
			"and remove them from the endpoint", ErrEndpointRefused)
	}
	endpoint = openobserve.CanonicalEndpoint(endpoint)
	if !p.AllowInsecure {
		if u.Scheme == "http" {
			return fmt.Errorf("%w: endpoint %q uses plain http, which sends credentials unencrypted; "+
				"use https or set %s=true on the operator", ErrEndpointRefused, endpoint, EnvAllowInsecure)
		}
		if !tlsVerify {
			return fmt.Errorf("%w: tlsVerify: false is refused; use caBundleSecretRef for a private CA "+
				"or set %s=true on the operator", ErrEndpointRefused, EnvAllowInsecure)
		}
	}
	if p.AllowAny {
		return nil
	}
	if len(p.AllowedEndpoints) == 0 {
		return fmt.Errorf("%w: the operator has no endpoint allowlist; the administrator must set %s "+
			"(Helm value config.allowedEndpoints, or the openobserve-operator-config ConfigMap) "+
			"or %s=true to accept any endpoint, and restart the operator",
			ErrEndpointRefused, EnvAllowedEndpoints, EnvAllowAny)
	}
	for _, prefix := range p.AllowedEndpoints {
		if matchesPrefix(u, prefix) {
			return nil
		}
	}
	return fmt.Errorf("%w: endpoint %q is not in %s", ErrEndpointRefused, endpoint, EnvAllowedEndpoints)
}

// matchesPrefix compares scheme, host and port exactly and the path on segment boundaries
func matchesPrefix(u *url.URL, prefix string) bool {
	p, err := url.Parse(prefix)
	if err != nil || p.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, p.Scheme) || hostPort(u) != hostPort(p) {
		return false
	}
	want := strings.TrimRight(p.Path, "/")
	got := strings.TrimRight(u.Path, "/")
	return want == "" || got == want || strings.HasPrefix(got, want+"/")
}

// hostPort returns the lowercased host with the scheme's default port filled in
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// Permits reports whether resources in namespace ns may use config
func Permits(config *v1.OpenObserveConfig, ns string) bool {
	if ns == config.Namespace {
		return true
	}
	for _, allowed := range config.Spec.AllowedNamespaces {
		if allowed == "*" || allowed == ns {
			return true
		}
	}
	return false
}

// Get loads the Config that ref names for a resource in namespace ns, refusing namespaces the Config does not grant
func Get(ctx context.Context, c client.Reader, ref v1.ConfigReference, ns string) (*v1.OpenObserveConfig, error) {
	configNamespace := ref.Namespace
	if configNamespace == "" {
		configNamespace = ns
	}
	config := &v1.OpenObserveConfig{}
	if err := c.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: configNamespace}, config); err != nil {
		err = fmt.Errorf("failed to get OpenObserveConfig '%s' in namespace '%s': %w", ref.Name, configNamespace, err)
		if apierrors.IsNotFound(err) {
			return nil, &markedError{err, ErrConfigNotFound}
		}
		return nil, &markedError{err, ErrUnreadable}
	}
	if !Permits(config, ns) {
		return nil, fmt.Errorf("%w: OpenObserveConfig '%s/%s' does not list namespace '%s' in spec.allowedNamespaces",
			ErrNotPermitted, configNamespace, ref.Name, ns)
	}
	return config, nil
}

// IsConfigNotFound reports whether err says the Config a configRef names does not exist.
func IsConfigNotFound(err error) bool {
	return errors.Is(err, ErrConfigNotFound)
}

// IsSecretNotFound reports whether err says a Config's credentials or CA bundle Secret does not exist.
func IsSecretNotFound(err error) bool {
	return errors.Is(err, ErrSecretNotFound)
}

// IsUnreadable reports whether err comes from a Config or credentials Secret read that failed.
func IsUnreadable(err error) bool {
	return errors.Is(err, ErrUnreadable)
}

// IsNotPermitted reports whether err comes from a configRef the Config does not grant
func IsNotPermitted(err error) bool {
	return errors.Is(err, ErrNotPermitted)
}

// TLSVerify returns the Config's tlsVerify, true when unset
func TLSVerify(config *v1.OpenObserveConfig) bool {
	return config.Spec.TLSVerify == nil || *config.Spec.TLSVerify
}

// Credentials are the values read from a Config's Secrets.
type Credentials struct {
	Username, Password, Token string
	CA                        []byte
}

// ReadCredentials reads the Config's credentials and CA bundle, always from the Config's own namespace
func ReadCredentials(ctx context.Context, c client.Reader, config *v1.OpenObserveConfig) (*Credentials, error) {
	secret := &corev1.Secret{}
	name := config.Spec.CredentialsSecretRef.Name
	if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: config.Namespace}, secret); err != nil {
		return nil, secretReadError(fmt.Errorf("failed to get credentials secret %s: %w", name, err))
	}
	creds := &Credentials{}
	username, hasUsername := secret.Data["username"]
	if config.Spec.CredentialsSecretRef.Key == "token" {
		token, hasToken := secret.Data["token"]
		if !hasUsername {
			return nil, fmt.Errorf("secret %s with key='token' must contain 'username' field for service account email", name)
		}
		if !hasToken {
			return nil, fmt.Errorf("secret %s does not contain 'token' key", name)
		}
		creds.Username, creds.Token = string(username), string(token)
	} else {
		password, hasPassword := secret.Data["password"]
		if !hasUsername {
			return nil, fmt.Errorf("secret %s does not contain 'username' key", name)
		}
		if !hasPassword {
			return nil, fmt.Errorf("secret %s does not contain 'password' key", name)
		}
		creds.Username, creds.Password = string(username), string(password)
	}
	if err := emptyCredentials(name, creds, config.Spec.CredentialsSecretRef.Key == "token"); err != nil {
		return nil, err
	}
	if err := unresolvedCredentials(name, creds); err != nil {
		return nil, err
	}

	if ref := config.Spec.CABundleSecretRef; ref != nil {
		key := ref.Key
		if key == "" {
			key = defaultCAKey
		}
		caSecret := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: config.Namespace}, caSecret); err != nil {
			return nil, secretReadError(fmt.Errorf("failed to get CA bundle secret %s: %w", ref.Name, err))
		}
		ca, ok := caSecret.Data[key]
		if !ok || len(ca) == 0 {
			return nil, fmt.Errorf("CA bundle secret %s has no key %q", ref.Name, key)
		}
		creds.CA = ca
	}
	return creds, nil
}

// IsUnresolvedCredentials reports whether err comes from a credentials Secret that holds an o2 export placeholder.
func IsUnresolvedCredentials(err error) bool {
	return errors.Is(err, ErrUnresolvedCredentials)
}

// IsEmptyCredentials reports whether err comes from a credentials Secret with an empty username, password or token.
func IsEmptyCredentials(err error) bool {
	return errors.Is(err, ErrEmptyCredentials)
}

// emptyCredentials refuses an empty username or secret, which would build a client that sends no Authorization header.
func emptyCredentials(name string, creds *Credentials, token bool) error {
	var keys []string
	if creds.Username == "" {
		keys = append(keys, "username")
	}
	switch {
	case token && creds.Token == "":
		keys = append(keys, "token")
	case !token && creds.Password == "":
		keys = append(keys, "password")
	}
	if len(keys) == 0 {
		return nil
	}
	label, verb := "key", "is"
	if len(keys) > 1 {
		label, verb = "keys", "are"
	}
	return fmt.Errorf("credentialsSecretRef: Secret %s, %s %s %s %w: put the credential in the Secret; nothing is sent to OpenObserve until then",
		name, label, strings.Join(keys, ", "), verb, ErrEmptyCredentials)
}

// unresolvedCredentials refuses credentials holding the export placeholder, naming the Secret's keys but never their values.
func unresolvedCredentials(name string, creds *Credentials) error {
	var keys []string
	for _, kv := range [][2]string{{"username", creds.Username}, {"password", creds.Password}, {"token", creds.Token}} {
		if openobserve.IsSecretPlaceholder(kv[1]) {
			keys = append(keys, kv[0])
		}
	}
	if len(keys) == 0 {
		return nil
	}
	label := "key"
	if len(keys) > 1 {
		label = "keys"
	}
	return fmt.Errorf("credentialsSecretRef: Secret %s, %s %s %w: put the real credential in the Secret; nothing is sent to OpenObserve until then",
		name, label, strings.Join(keys, ", "), ErrUnresolvedCredentials)
}

// NewClient checks the Config against the operator policy, then builds a client bound to ctx
func NewClient(ctx context.Context, c client.Reader, config *v1.OpenObserveConfig) (*openobserve.Client, error) {
	// The policy is checked before the Secret is read, so a refused endpoint never receives credentials.
	if err := PolicyFromEnv().Check(config.Spec.Endpoint, TLSVerify(config)); err != nil {
		return nil, err
	}
	creds, err := ReadCredentials(ctx, c, config)
	if err != nil {
		return nil, err
	}
	o2, err := openobserve.NewClientWithCA(config.Spec.Endpoint, creds.Username, creds.Password, creds.Token,
		TLSVerify(config), creds.CA)
	if err != nil {
		return nil, fmt.Errorf("failed to build the OpenObserve client: %w", err)
	}
	return o2.WithContext(ctx), nil
}

// secretReadError marks a failed read of a Config's Secret: missing, or present but unreadable.
func secretReadError(err error) error {
	if apierrors.IsNotFound(err) {
		return &markedError{err, ErrSecretNotFound}
	}
	return &markedError{err, ErrUnreadable}
}
