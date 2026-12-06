package jara

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func connectExistingJaraHost(reader *bufio.Reader) (Remote, error) {
	fmt.Println("Enter the SSH details for the existing Jara service. You can leave optional fields blank to use your SSH config or agent.")
	fmt.Println("Use the private key whose public key is authorized on the Jara host.")
	host, err := askSetup(reader, "Jara host address or SSH alias", "")
	if err != nil {
		return Remote{}, err
	}
	if host == "" {
		return Remote{}, fmt.Errorf("Jara host address or SSH alias is required")
	}

	port, err := askSetupPort(reader, "Jara SSH port (blank uses SSH config; commonly 2222)")
	if err != nil {
		return Remote{}, err
	}
	user, err := askSetup(reader, "Jara SSH username (commonly agent)", "")
	if err != nil {
		return Remote{}, err
	}
	identity, err := askSetupKey(reader, "Private SSH key path (blank uses SSH config or agent)")
	if err != nil {
		return Remote{}, err
	}

	remote := Remote{Host: host, Port: port, User: user, Identity: identity}
	if err = validateRemote(remote); err != nil {
		return Remote{}, err
	}
	return remote, nil
}

// askSetupPort asks for an optional SSH port; blank is 0.
func askSetupPort(reader *bufio.Reader, prompt string) (int, error) {
	text, err := askSetup(reader, prompt, "")
	if err != nil || text == "" {
		return 0, err
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("SSH port must be between 1 and 65535")
	}
	return port, nil
}

// askSetupKey asks for an optional private key path, made absolute.
func askSetupKey(reader *bufio.Reader, prompt string) (string, error) {
	identity, err := askSetupPath(reader, prompt, "")
	if err != nil || identity == "" {
		return "", err
	}
	if strings.HasPrefix(identity, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		identity = filepath.Join(home, identity[2:])
	}
	return filepath.Abs(identity)
}
