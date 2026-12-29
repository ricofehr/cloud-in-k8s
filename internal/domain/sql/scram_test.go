package sql

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// The exchange of RFC 7677, section 3, which PostgreSQL's own SCRAM test suite uses too: user
// "user", password "pencil", 4096 iterations.
const (
	rfcSalt            = "W22ZaJ0SNY7soEsUEjb6gQ=="
	rfcClientFirstBare = "n=user,r=rOprNGfwEbeRWgbNEkqO"
	rfcServerFirst     = "r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"
	rfcClientFinal     = "c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
	rfcClientProof     = "dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ="
	rfcServerSignature = "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4="
)

func parseVerifier(t *testing.T, verifier string) (salt, storedKey, serverKey []byte) {
	t.Helper()
	rest, found := strings.CutPrefix(verifier, "SCRAM-SHA-256$4096:")
	if !found {
		t.Fatalf("verifier %q lacks the SCRAM-SHA-256$4096: prefix", verifier)
	}
	saltPart, keys, _ := strings.Cut(rest, "$")
	storedPart, serverPart, _ := strings.Cut(keys, ":")
	decode := func(text string) []byte {
		t.Helper()
		raw, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			t.Fatalf("verifier part %q is not base64: %v", text, err)
		}
		return raw
	}
	return decode(saltPart), decode(storedPart), decode(serverPart)
}

func TestScramVerifierAuthenticatesTheRFCExchange(t *testing.T) {
	salt, err := base64.StdEncoding.DecodeString(rfcSalt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := ScramSHA256VerifierWithSalt("pencil", salt)
	if err != nil {
		t.Fatal(err)
	}
	gotSalt, storedKey, serverKey := parseVerifier(t, verifier)
	if !bytes.Equal(gotSalt, salt) {
		t.Errorf("salt: got %x, want %x", gotSalt, salt)
	}

	authMessage := strings.Join([]string{rfcClientFirstBare, rfcServerFirst, rfcClientFinal}, ",")
	proof, err := base64.StdEncoding.DecodeString(rfcClientProof)
	if err != nil {
		t.Fatal(err)
	}
	// The server recovers ClientKey from the proof and the stored key, and checks that it hashes
	// to the stored key: this is how PostgreSQL authenticates the client.
	signature := hmacSHA256(storedKey, authMessage)
	clientKey := make([]byte, len(proof))
	for i := range proof {
		clientKey[i] = proof[i] ^ signature[i]
	}
	if hashed := sha256.Sum256(clientKey); !bytes.Equal(hashed[:], storedKey) {
		t.Error("the client proof of the RFC exchange does not validate against the verifier")
	}
	if got := base64.StdEncoding.EncodeToString(hmacSHA256(serverKey, authMessage)); got != rfcServerSignature {
		t.Errorf("server signature: got %s, want %s", got, rfcServerSignature)
	}
}

func TestScramVerifier(t *testing.T) {
	first, err := ScramSHA256Verifier("s3cret pass")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ScramSHA256Verifier("s3cret pass")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Error("two verifiers of one password share a salt")
	}
	salt, storedKey, serverKey := parseVerifier(t, first)
	if len(salt) != 16 || len(storedKey) != sha256.Size || len(serverKey) != sha256.Size {
		t.Errorf("sizes: salt %d, stored key %d, server key %d", len(salt), len(storedKey), len(serverKey))
	}
	if strings.Contains(first, "s3cret") {
		t.Error("the verifier holds the password")
	}
	again, err := ScramSHA256VerifierWithSalt("s3cret pass", salt)
	if err != nil || again != first {
		t.Errorf("same password and salt: got %q, %v, want %q", again, err, first)
	}
	other, err := ScramSHA256VerifierWithSalt("another", salt)
	if err != nil || other == first {
		t.Errorf("another password: got %q, %v", other, err)
	}
}

func TestScramVerifierRefusesUnsupportedPasswords(t *testing.T) {
	for _, password := range []string{"", "pässword", "tab\tbed", "new\nline"} {
		if _, err := ScramSHA256Verifier(password); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", password, err)
		}
	}
}
