// Command issuer is the identity provider of the end-to-end suite: it makes a signing key,
// prints the key set a provider carries inline, and mints the ID tokens people present to the
// platform's token exchange. The platform verifies them with the inline keys and never calls
// it, so it serves nothing.
//
// Usage:
//
//	issuer key <key file>
//	issuer jwks <key file>
//	issuer token -key <key file> -issuer <issuer URI> -audience <client id> -subject <subject> [-groups a,b] [-lifetime 10m]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

// keyID names the suite's signing key in the key set and in the header of its tokens.
const keyID = "e2e-1"

const usage = `Usage:
  issuer key <key file>      write a new signing key
  issuer jwks <key file>     print the public key set, for a provider's inline keys
  issuer token -key <key file> -issuer <issuer URI> -audience <client id> -subject <subject> [-groups a,b] [-lifetime 10m]
                             print an ID token
`

var errUsage = errors.New("unexpected arguments")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "issuer: %v\n", err)
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, usage)
		}
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch command, rest := args[0], args[1:]; command {
	case "key":
		return writeKey(rest)
	case "jwks":
		return printJWKS(rest, out)
	case "token":
		return printToken(rest, out)
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, command)
	}
}

func writeKey(args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	key, err := oidctest.GenerateKey(keyID)
	if err != nil {
		return err
	}
	encoded, err := key.PEM()
	if err != nil {
		return err
	}
	return os.WriteFile(args[0], encoded, 0o600) //nolint:gosec // G703: the path is the operator's argument.
}

func readKey(path string) (oidctest.Key, error) {
	encoded, err := os.ReadFile(path) //nolint:gosec // G304: the path is the operator's argument.
	if err != nil {
		return oidctest.Key{}, fmt.Errorf("read the key file: %w", err)
	}
	return oidctest.ParseKey(keyID, encoded)
}

func printJWKS(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errUsage
	}
	key, err := readKey(args[0])
	if err != nil {
		return err
	}
	jwks, err := oidctest.JWKS(key)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, jwks)
	return err
}

func printToken(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("token", flag.ContinueOnError)
	keyPath := flags.String("key", "", "key file written by the key command")
	issuer := flags.String("issuer", "", "issuer URI, the iss claim")
	audience := flags.String("audience", "", "client id of the provider, the aud claim")
	subject := flags.String("subject", "", "subject, the sub claim")
	groups := flags.String("groups", "", "comma-separated groups, the groups claim")
	lifetime := flags.Duration("lifetime", 10*time.Minute, "how long the token is valid")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" || *issuer == "" || *audience == "" || *subject == "" {
		return errors.New("token needs -key, -issuer, -audience and -subject")
	}
	key, err := readKey(*keyPath)
	if err != nil {
		return err
	}
	claims := oidctest.IDTokenClaims(*issuer, *subject, *audience, time.Now(), *lifetime)
	claims["groups"] = []string{}
	if *groups != "" {
		claims["groups"] = strings.Split(*groups, ",")
	}
	signed, err := key.Sign(claims)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, signed)
	return err
}
