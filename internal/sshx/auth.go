package sshx

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
)

// ReadKeyFile reads and validates a private key file (OpenSSH or PEM, not
// passphrase-protected). A leading ~ is expanded. The returned bytes are what
// gets stored (encrypted) in the vault.
func ReadKeyFile(path string) ([]byte, error) {
	p := strings.TrimSpace(path)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		p = home + strings.TrimPrefix(p, "~")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	if _, err := ParseKey(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ParseKey parses a private key.
func ParseKey(pem []byte) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if errors.As(err, &pm) {
			return nil, errors.New("the private key is passphrase-protected, which is not supported yet")
		}
		return nil, fmt.Errorf("not a valid private key: %w", err)
	}
	return signer, nil
}

// authMethods builds the SSH auth methods for the host login: the private key
// when KeyPEM is set, otherwise the password.
func authMethods(c Credentials) ([]ssh.AuthMethod, error) {
	if len(c.KeyPEM) > 0 {
		signer, err := ParseKey(c.KeyPEM)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	return []ssh.AuthMethod{
		ssh.Password(c.Password),
		ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			ans := make([]string, len(qs))
			for i := range ans {
				ans[i] = c.Password
			}
			return ans, nil
		}),
	}, nil
}
