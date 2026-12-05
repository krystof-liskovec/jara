package jara

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"path"
	"strings"
)

func cloneRepositoryCommand(c Config, args []string) error {
	f := flag.NewFlagSet("clone", flag.ContinueOnError)
	remoteName := f.String("remote", c.Default, "remote Jara host")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return fmt.Errorf("usage: jara clone [--remote NAME] REPOSITORY_URL")
	}
	origin, err := validateRepositoryCloneURL(f.Arg(0))
	if err != nil {
		return err
	}
	if *remoteName == "" {
		return fmt.Errorf("select a Jara host with --remote or configure a default using `jara remote use NAME`")
	}
	remote, ok := c.Remotes[*remoteName]
	if !ok {
		return fmt.Errorf("unknown remote %q", *remoteName)
	}
	if err = validateRemote(remote); err != nil {
		return err
	}
	return cloneAndOpenRepository(remote, origin)
}

func browseRepositories(c Config) error {
	remoteName, err := chooseMenuRemote(c, "Browse repositories")
	if err != nil || remoteName == "" {
		return err
	}
	remote := c.Remotes[remoteName]
	origin, err := chooseRepository(remoteRepositorySource{remote: remote})
	if err != nil {
		return err
	}
	return cloneAndOpenRepository(remote, origin)
}

func cloneAndOpenRepository(remote Remote, origin string) error {
	name := repositoryName(origin)
	id := workspaceID("url-clone", origin)
	if err := rpc(remote, Request{Op: "clone", ID: id, Name: name, URL: origin}, nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Opening %s on the Jara host.\n", name)
	return openRemote(remote, Request{ID: id})
}

func repositoryName(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return "repository"
	}
	name := strings.TrimSuffix(path.Base(strings.TrimRight(u.Path, "/")), ".git")
	if name == "" || name == "." || name == "/" {
		return "repository"
	}
	return name
}
