package jara

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
)

func uninstallCommand(c *Config, args []string) error {
	removeVolumes := false
	var positional []string
	for _, arg := range args {
		if arg == "--volumes" {
			removeVolumes = true
		} else if strings.HasPrefix(arg, "-") {
			return fmt.Errorf("unknown uninstall option %q", arg)
		} else {
			positional = append(positional, arg)
		}
	}
	name := ""
	if len(positional) > 1 {
		return fmt.Errorf("use jara deployment uninstall [NAME] [--volumes]")
	}
	if len(positional) == 1 {
		name = positional[0]
	} else {
		name = c.Default
	}
	if !nameRE.MatchString(name) {
		return fmt.Errorf("select a valid remote name")
	}
	deployment, ok := c.HostDeployments[name]
	if !ok {
		return fmt.Errorf("%q was not deployed by guided setup; use jara remote remove %s to forget its local connection", name, name)
	}
	if err := validateRemote(deployment.Admin); err != nil {
		return fmt.Errorf("invalid saved host connection: %w", err)
	}
	actualName := deploymentName(name, deployment)
	if !validGuidedDeploymentDirectory(actualName, deployment.Directory) {
		return fmt.Errorf("saved deployment directory is invalid; refusing to remove it")
	}
	generatedServiceKey := deployment.ServiceKeyMode == "" || deployment.ServiceKeyMode == "generated"
	if deployment.ServiceKeyMode != "" && deployment.ServiceKeyMode != "generated" && deployment.ServiceKeyMode != "existing" {
		return fmt.Errorf("saved service key mode is invalid; refusing to uninstall")
	}
	serviceKey := ""
	keyPairExists := false
	var err error
	if generatedServiceKey {
		serviceKey, err = jaraServiceKeyPath(name)
		if err != nil {
			return err
		}
		keyPairExists, err = serviceKeyPairExists(serviceKey)
		if err != nil {
			return err
		}
	}
	volumeMessage := "Workspace files, Codex login, Git credentials, history, and host keys in Docker volumes will be kept. Local workspace links will also be kept so a redeployment can reuse them."
	volumeCommands := ""
	lowerName := strings.ToLower(actualName)
	if removeVolumes {
		volumeMessage = "This permanently deletes workspace files, Codex login, Git credentials, history, and host keys. A reinstall will have a new SSH host fingerprint."
		project := "jara-" + lowerName
		for _, volume := range []string{project + "-agent-home", project + "-host-keys"} {
			volumeCommands += "; if docker volume inspect " + quote(volume) + " >/dev/null 2>&1; then docker volume rm " + quote(volume) + " || exit; fi"
		}
	}
	fmt.Printf("This will stop Jara on %s and remove its deployment files. %s\n", deployment.Admin.Host, volumeMessage)
	if keyPairExists {
		fmt.Printf("The local Jara access key pair at %s will be kept unless you choose to remove it.\n", serviceKey)
	} else if !generatedServiceKey {
		fmt.Println("The existing SSH key you selected is user-owned and will not be removed.")
	}
	confirmed, err := askYesFromStdin("Continue?", false)
	if err != nil {
		return err
	}
	if !confirmed {
		return nil
	}
	removeLocalKey := false
	if keyPairExists {
		removeLocalKey, err = askYesFromStdin("Also remove the local Jara SSH key pair?", false)
		if err != nil {
			return err
		}
	}
	// Not while an upgrade, update or key change replaces the container.
	release, err := lockDeploymentForUninstall(deployment.Admin, actualName)
	if err != nil {
		return err
	}
	defer release()
	command := uninstallHostCommand(lowerName) + volumeCommands + "; rm -rf -- " + `"$HOME/` + deployment.Directory + `"`
	if err = runBootstrapSSH(deployment.Admin, command, nil); err != nil {
		return fmt.Errorf("remove Jara from host: %w", err)
	}
	if removeVolumes {
		forgetRemote(c, name)
	} else {
		forgetRemotePreservingWorkspaces(c, name)
	}
	if err = saveConfig(*c); err != nil {
		return err
	}
	keyStatus := "kept"
	if removeLocalKey {
		if err = removeServiceKeyPair(serviceKey); err != nil {
			return fmt.Errorf("Jara was removed, but local key cleanup failed: %w", err)
		}
		keyStatus = "removed"
	} else if !keyPairExists && generatedServiceKey {
		keyStatus = "not found"
	} else if !generatedServiceKey {
		keyStatus = "user-provided key kept"
	}
	fmt.Printf("Jara was removed. Docker volumes were preserved unless --volumes was specified; local Jara access key pair: %s.\n", keyStatus)
	return nil
}

func serviceKeyPairExists(privatePath string) (bool, error) {
	for _, file := range []string{privatePath, privatePath + ".pub"} {
		if _, err := os.Lstat(file); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
	}
	return false, nil
}

func removeServiceKeyPair(privatePath string) error {
	var failures []string
	for _, file := range []string{privatePath, privatePath + ".pub"} {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			failures = append(failures, fmt.Sprintf("%s: %v", file, err))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func askYesFromStdin(prompt string, defaultYes bool) (bool, error) {
	reader := bufio.NewReader(os.Stdin)
	return askYes(reader, prompt, defaultYes)
}

func forgetRemote(c *Config, name string) {
	forgetRemoteConfig(c, name, false)
}

func forgetRemotePreservingWorkspaces(c *Config, name string) {
	forgetRemoteConfig(c, name, true)
}

func forgetRemoteConfig(c *Config, name string, preserveWorkspaces bool) {
	delete(c.Remotes, name)
	delete(c.HostDeployments, name)
	if !preserveWorkspaces {
		for path, binding := range c.Bindings {
			if binding.Remote == name {
				delete(c.Bindings, path)
			}
		}
		for key, association := range c.Associations {
			if association.Remote == name {
				delete(c.Associations, key)
			}
		}
	}
	if c.Default == name {
		// The next remote in rank becomes the default.
		c.Default = ""
		if ranked := c.rankedRemotes(); len(ranked) > 0 {
			c.Default = ranked[0]
		}
	}
	c.Order = c.rankedRemotes()
}

// uninstallHostCommand removes a guided deployment's containers, the agent
// container and any an interrupted upgrade left for rollback, then its
// images, including upgrade and update tags. An image still in use is
// reported and kept rather than stopping the uninstall halfway.
func uninstallHostCommand(lowerName string) string {
	container, project := quote("jara-agent-"+lowerName), "jara-"+lowerName
	command := "if docker container inspect " + container + " >/dev/null 2>&1; then docker rm -f " + container + " || exit; fi"
	command += "; for name in $(docker ps -a --format '{{.Names}}'); do case \"$name\" in " + container + "-rollback-*) docker rm -f \"$name\" || exit;; esac; done"
	command += "; for image in " + container + " $(docker image ls --format '{{.Repository}}:{{.Tag}}' " + quote("jara-upgrade-"+project) +
		"; docker image ls --format '{{.Repository}}:{{.Tag}}' " + quote("jara-update-"+project) + ")" +
		"; do if docker image inspect \"$image\" >/dev/null 2>&1; then docker image rm \"$image\" >/dev/null || echo \"Kept image $image; remove it with docker image rm.\" >&2; fi; done"
	return command
}

// lockDeploymentForUninstall takes the deployment lock that upgrades, host
// updates and key changes hold.
func lockDeploymentForUninstall(admin Remote, name string) (func(), error) {
	runner := hostSSHRunner{remote: admin}
	homeData, err := runner.shell(20*time.Second, `printf '%s' "$HOME"`, nil, false)
	if err != nil {
		return nil, fmt.Errorf("find Docker host home: %w", err)
	}
	home := strings.TrimSpace(string(homeData))
	if !path.IsAbs(home) || strings.ContainsAny(home, "\r\n\x00") {
		return nil, fmt.Errorf("Docker host returned an invalid home directory")
	}
	lock, err := acquireRemoteDeployLock(runner, path.Join(home, ".jara-deploy-"+name+".upgrade.lock"), "", "uninstall", os.Stderr)
	if err != nil {
		return nil, err
	}
	return func() {
		if releaseErr := lock.release(); releaseErr != nil {
			fmt.Fprintln(os.Stderr, "WARNING: could not release deployment lock:", releaseErr)
		}
	}, nil
}
