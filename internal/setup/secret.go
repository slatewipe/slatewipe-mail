package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/slatewipe/slatewipe-mail/internal/config"
)

// secret asks where the password or key is kept and returns the command that
// prints it. The secret itself never passes through this tool's questions,
// which would show it on the screen.
func (s *Setup) secret(ctx context.Context, env, account, current string, failed bool) (string, error) {
	what := "password"
	if env == config.KeyEnv {
		what = "API key"
	}
	if os.Getenv(env) != "" {
		s.Term.Printf("     Using the environment variable %s.\n", env)
		if failed {
			return "", errors.New("change or remove the environment variable " + env + " and run this again")
		}
		return current, nil
	}
	if s.Keychain != nil {
		options := []string{"Save it in the macOS keychain", "A command prints it, for example from a password manager"}
		preset := 0
		if current != "" {
			options = append(options, "Keep: "+current)
			if !failed {
				preset = 2
			}
		}
		s.Term.Printf("     Where is the %s?\n", what)
		choice, err := s.Term.Choose(ctx, "Choice", options, preset)
		if err != nil {
			return "", err
		}
		switch choice {
		case 0:
			return s.Keychain(ctx, account)
		case 2:
			return current, nil
		}
	}
	return s.Term.Field(ctx, "Command that prints the "+what+", like pass show slatewipe/"+account, current, func(v string) error {
		if v == "" {
			return errors.New("the command is missing")
		}
		return nil
	})
}

const service = "slatewipe-mail"

// MacKeychain lets the "security" program of macOS ask for the secret, so that
// it appears neither on the screen nor in the list of processes.
func MacKeychain(ctx context.Context, account string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "add-generic-password", "-U", "-s", service, "-a", account, "-w") //nolint:gosec // no shell
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", errors.New("the keychain did not save it, please try again")
	}
	return "/usr/bin/security find-generic-password -s " + service + " -a " + quote(account) + " -w", nil
}

// quote makes s one word for the shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
