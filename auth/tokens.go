package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

const (
	TokenPrefixSession      = "yfs_"
	TokenPrefixUser         = "yfu_"
	TokenPrefixApplication  = "yfa_"
	TokenPrefixInstallation = "yfi_"
)

// GenerateOpaqueToken creates a 256-bit cryptographically random opaque bearer/session secret.
// Only tokenPrefix (non-secret display identifier) and tokenHashHex (SHA-256 verifier)
// should be persisted; rawToken is returned once to the caller and never stored.
func GenerateOpaqueToken(prefix string) (rawToken, tokenPrefix, tokenHashHex string, err error) {
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", "", yerrors.Wrap(err, yerrors.CodeInternal, "failed generating cryptographic token")
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw[:])
	rawToken = prefix + encoded
	dispLen := len(prefix) + 8
	if dispLen > len(rawToken) {
		dispLen = len(rawToken)
	}
	tokenPrefix = rawToken[:dispLen]
	tokenHashHex = HashToken(rawToken)
	return rawToken, tokenPrefix, tokenHashHex, nil
}

// HashToken computes the 64-character lowercase hex SHA-256 verifier for an opaque secret.
func HashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// EqualTokenHash compares two token hash strings in constant time.
func EqualTokenHash(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// IssuedToken is returned once upon credential creation; RawToken is never stored.
type IssuedToken struct {
	TokenID     string
	TokenPrefix string
	RawToken    string
	ExpiresAt   *string
}

// String redacts RawToken so accidentally formatting IssuedToken cannot leak secrets.
func (t IssuedToken) String() string {
	return fmt.Sprintf("IssuedToken{TokenID:%q, Prefix:%q, RawToken:[REDACTED]}", t.TokenID, t.TokenPrefix)
}
