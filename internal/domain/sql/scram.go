package sql

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	// scramIterations is PostgreSQL's default iteration count for SCRAM-SHA-256.
	scramIterations = 4096
	scramSaltLength = 16
	scramKeyLength  = sha256.Size
)

// ScramSHA256Verifier turns a password into the salted verifier PostgreSQL keeps for it,
// "SCRAM-SHA-256$4096:<salt>$<StoredKey>:<ServerKey>" (RFC 5802, RFC 7677), with a random salt.
// PostgreSQL stores such a string as it is, so the platform never has to keep the password.
func ScramSHA256Verifier(password string) (string, error) {
	salt := make([]byte, scramSaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", apierror.Wrap(apierror.Internal, err, "internal error")
	}
	return ScramSHA256VerifierWithSalt(password, salt)
}

// ScramSHA256VerifierWithSalt is ScramSHA256Verifier with the salt given, which tests need.
//
// PostgreSQL and its clients normalize a password with SASLprep before they hash it. Printable
// ASCII is left as it is by SASLprep, and other characters would need Unicode tables this
// package does not carry, so a password with any is refused.
func ScramSHA256VerifierWithSalt(password string, salt []byte) (string, error) {
	if err := checkPasswordCharacters(password); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, scramKeyLength)
	if err != nil {
		return "", apierror.Wrap(apierror.Internal, err, "internal error")
	}
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	encoding := base64.StdEncoding
	return fmt.Sprintf("SCRAM-SHA-256$%s:%s$%s:%s", strconv.Itoa(scramIterations),
		encoding.EncodeToString(salt), encoding.EncodeToString(storedKey[:]), encoding.EncodeToString(serverKey)), nil
}

func checkPasswordCharacters(password string) error {
	if password == "" {
		return apierror.New(apierror.InvalidArgument, "password must not be empty")
	}
	for _, char := range password {
		if char > 0x7e || char < 0x20 {
			return apierror.New(apierror.InvalidArgument, "password must hold printable ASCII characters only")
		}
	}
	return nil
}

func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}
