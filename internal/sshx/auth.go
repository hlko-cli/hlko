package sshx

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
)

// LooksLikePath reports whether the login secret reads like a key-file path
// (so the UI can stop masking it) rather than a password.
func LooksLikePath(s string) bool {
	t := strings.TrimSpace(s)
	for _, p := range []string{"/", "~/", "./", "../"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return t == "~" || strings.HasSuffix(t, ".pem") || strings.HasSuffix(t, ".key")
}

// ParseSecret decides whether what the user typed in the password field is a
// password or the path to a private key (e.g. an EC2 .pem). A path-like value
// that does not point at a file is an error, not a password.
func ParseSecret(s string) (password, keyPath string, err error) {
	if !LooksLikePath(s) {
		return s, "", nil
	}
	t := strings.TrimSpace(s)
	if t == "~" || strings.HasPrefix(t, "~/") {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", "", herr
		}
		t = home + strings.TrimPrefix(t, "~")
	}
	st, serr := os.Stat(t)
	if serr != nil || st.IsDir() {
		return "", "", fmt.Errorf("key file %q not found (values that look like paths are treated as key files)", strings.TrimSpace(s))
	}
	return "", t, nil
}

// authMethods builds the SSH auth methods for the host login: the private key
// when KeyPath is set, otherwise the password.
func authMethods(c Credentials) ([]ssh.AuthMethod, error) {
	if c.KeyPath != "" {
		signer, err := loadSigner(c.KeyPath)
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

func loadSigner(path string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if errors.As(err, &pm) {
			return nil, errors.New("key file is passphrase-protected, which is not supported yet")
		}
		return nil, fmt.Errorf("parse key file: %w", err)
	}
	return signer, nil
}
