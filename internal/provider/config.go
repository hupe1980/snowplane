// Package provider contains shared utilities for resolving ProviderConfig
// resources and building Snowflake client configurations.
package provider

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

// AllowedTokenPathPrefixes lists the directory prefixes that tokenFilePath is
// restricted to. This prevents path traversal attacks where a malicious
// ProviderConfig reads arbitrary files from the operator pod filesystem.
var AllowedTokenPathPrefixes = []string{
	"/var/run/secrets/",
}

// BuildSnowflakeConfig constructs a snowflake.Config from a ProviderConfig
// and its referenced Secret. For WorkloadIdentity authentication, the secret
// parameter must be nil — the gosnowflake driver reads the token file natively.
func BuildSnowflakeConfig(pc *snowplanev1alpha1.ProviderConfig, secret *corev1.Secret) (snowflake.Config, error) {
	cfg := snowflake.Config{
		Account:                 pc.Spec.Account,
		User:                    pc.Spec.User,
		Region:                  pc.Spec.Region,
		Role:                    pc.Spec.Role,
		Warehouse:               pc.Spec.Warehouse,
		StatementTimeoutSeconds: 300, // 5 minutes — matches DefaultReconcileTimeout
	}

	switch pc.Spec.AuthenticationType {
	case snowplanev1alpha1.AuthenticationTypeWorkloadIdentity:
		// Only the OIDC attestation reads a projected token. Cloud-native
		// providers use their respective credential chains instead.
		if pc.Spec.WorkloadIdentity == nil {
			return snowflake.Config{}, fmt.Errorf("spec.workloadIdentity is required for WorkloadIdentity authentication")
		}

		wif := pc.Spec.WorkloadIdentity
		cfg.WorkloadIdentityProvider = string(wif.GetProvider())
		if wif.GetProvider() == snowplanev1alpha1.WIFProviderOIDC {
			cfg.TokenFilePath = wif.GetTokenFilePath()
			if err := ValidateTokenFilePath(cfg.TokenFilePath); err != nil {
				return snowflake.Config{}, fmt.Errorf("invalid token file path: %w", err)
			}
		}

		return cfg, nil

	case snowplanev1alpha1.AuthenticationTypeKeyPair,
		snowplanev1alpha1.AuthenticationTypeUsernamePassword:
		// Secret-based authentication.
		if pc.Spec.Credentials.SecretRef == nil {
			return snowflake.Config{}, fmt.Errorf("spec.credentials.secretRef is required for %s authentication",
				pc.Spec.AuthenticationType)
		}

		if secret == nil {
			return snowflake.Config{}, fmt.Errorf("secret is required for %s authentication",
				pc.Spec.AuthenticationType)
		}

		key := pc.Spec.Credentials.SecretRef.Key

		data, ok := secret.Data[key]
		if !ok {
			return snowflake.Config{}, fmt.Errorf("secret %s/%s does not contain key %q",
				secret.Namespace, secret.Name, key)
		}

		switch pc.Spec.AuthenticationType {
		case snowplanev1alpha1.AuthenticationTypeKeyPair:
			// Optionally read the passphrase for encrypted PKCS#8 keys.
			// The passphrase must be in the same Secret, referenced by key name.
			if ppKey := pc.Spec.Credentials.PassphraseKey; ppKey != "" {
				ppData, ppOK := secret.Data[ppKey]

				if !ppOK {
					return snowflake.Config{}, fmt.Errorf("secret %s/%s does not contain passphrase key %q",
						secret.Namespace, secret.Name, ppKey)
				}

				cfg.Passphrase = append([]byte(nil), ppData...)
			}
			// Copy only after validation. The caller clears the private copy.
			cfg.PrivateKey = append([]byte(nil), data...)
		case snowplanev1alpha1.AuthenticationTypeUsernamePassword:
			cfg.Password = append([]byte(nil), data...)
		case snowplanev1alpha1.AuthenticationTypeWorkloadIdentity:
			// Handled by the outer switch; unreachable here.
		}

		return cfg, nil

	case "":
		return snowflake.Config{}, fmt.Errorf("authenticationType is required (valid values: %q, %q, %q)",
			snowplanev1alpha1.AuthenticationTypeKeyPair,
			snowplanev1alpha1.AuthenticationTypeUsernamePassword,
			snowplanev1alpha1.AuthenticationTypeWorkloadIdentity)
	default:
		return snowflake.Config{}, fmt.Errorf("unsupported authentication type: %q (valid values: %q, %q, %q)",
			pc.Spec.AuthenticationType,
			snowplanev1alpha1.AuthenticationTypeKeyPair,
			snowplanev1alpha1.AuthenticationTypeUsernamePassword,
			snowplanev1alpha1.AuthenticationTypeWorkloadIdentity)
	}
}

// ValidateTokenFilePath returns an error if path is outside the allowed prefixes.
// The path is cleaned (resolving . and ..) and symlinks are resolved before
// checking the prefix, preventing symlink-based bypass (e.g. a symlink at
// /var/run/secrets/evil -> /etc/shadow).
func ValidateTokenFilePath(path string) error {
	cleaned := filepath.Clean(path)

	// Resolve symlinks so a link inside the allowed tree that points
	// outside it is caught. EvalSymlinks also cleans the result.
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			// File may not be mounted yet (projected volume race).
			// Fall back to the cleaned path for the prefix check.
			resolved = cleaned
		} else {
			return fmt.Errorf("tokenFilePath %q: failed to resolve symlinks: %w", path, err)
		}
	}

	for _, prefix := range AllowedTokenPathPrefixes {
		if strings.HasPrefix(resolved, prefix) {
			return nil
		}
	}

	return fmt.Errorf("tokenFilePath %q is not under an allowed prefix %v", path, AllowedTokenPathPrefixes)
}

// ComputeHash isolates provider and Secret replacements, even with identical
// credentials. A metadata-only edit does not force a new connection.
// Uses null byte separators so "ab"+"cd" != "abc"+"d".
// For WorkloadIdentity, the hash includes the token file path and provider
// (not the token itself, which changes on every kubelet refresh).
func ComputeHash(cfg snowflake.Config, providerUID types.UID, credential *CredentialRevision) string {
	var credentialUID types.UID
	if credential != nil {
		credentialUID = credential.uid
	}
	h := sha256.New()

	// String fields.
	for _, v := range []string{
		string(providerUID), string(credentialUID),
		cfg.Account,
		cfg.User,
		cfg.Region,
		cfg.Role,
		cfg.Warehouse,
		cfg.TokenFilePath,
		cfg.WorkloadIdentityProvider,
	} {
		h.Write([]byte(v))
		h.Write([]byte{'\x00'})
	}

	// Credential fields are []byte — write directly without conversion.
	for _, b := range [][]byte{
		cfg.Password,
		cfg.PrivateKey,
		cfg.Passphrase,
	} {
		h.Write(b)
		h.Write([]byte{'\x00'})
	}

	return fmt.Sprintf("%x", h.Sum(nil))
}
