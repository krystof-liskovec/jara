package jara

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// gitCredentialTarget is a Git origin as HTTPS: workers clone over HTTPS with
// the token the control plane lends for the host.
type gitCredentialTarget struct {
	URL             string
	Host            string
	Path            string
	RewritePrefixes []string
}

var scpGitOriginRE = regexp.MustCompile(`^(?:([^@/:]+)@)?([^/:]+):(.+)$`)

func isSSHGitOrigin(origin string) bool {
	return strings.HasPrefix(origin, "ssh://") || !strings.Contains(origin, "://") && scpGitOriginRE.MatchString(origin)
}

func parseGitCredentialTarget(origin string) (gitCredentialTarget, error) {
	var target gitCredentialTarget
	var host, rewriteHost, repoPath, sshUser string
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			return target, fmt.Errorf("Git origin must not contain credentials, query parameters or fragments")
		}
		switch u.Scheme {
		case "https":
			if u.User != nil {
				return target, fmt.Errorf("Git origin must not contain credentials")
			}
			host, rewriteHost, repoPath = u.Host, u.Host, strings.TrimPrefix(u.Path, "/")
		case "ssh":
			if u.Port() != "" && u.Port() != "22" {
				return target, fmt.Errorf("SSH origin uses a custom port; use its HTTPS origin to configure Git credentials")
			}
			host, rewriteHost, repoPath = u.Hostname(), u.Host, strings.TrimPrefix(u.Path, "/")
			if u.User != nil {
				sshUser = u.User.Username()
			}
		default:
			return target, fmt.Errorf("Git credentials require an HTTPS or SSH origin")
		}
	} else {
		matched := scpGitOriginRE.FindStringSubmatch(origin)
		if matched == nil {
			return target, fmt.Errorf("Git origin must be an HTTPS URL, SSH URL or scp-style SSH URL")
		}
		sshUser, host, repoPath = matched[1], matched[2], matched[3]
		rewriteHost = host
	}
	host = strings.ToLower(host)
	rewriteHost = strings.ToLower(rewriteHost)
	if host == "" || strings.ContainsAny(host, "\r\n\x00 /\\") || repoPath == "" || strings.ContainsAny(repoPath, "\r\n\x00") {
		return target, fmt.Errorf("Git origin has an invalid host or repository path")
	}
	u := url.URL{Scheme: "https", Host: host, Path: "/" + strings.TrimPrefix(repoPath, "/")}
	target = gitCredentialTarget{URL: u.String(), Host: host, Path: strings.TrimPrefix(repoPath, "/")}
	if sshUser == "" {
		sshUser = "git"
	}
	if !regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(sshUser) {
		return target, fmt.Errorf("Git SSH origin has an invalid username")
	}
	target.RewritePrefixes = []string{"ssh://" + rewriteHost + "/", "ssh://" + sshUser + "@" + rewriteHost + "/"}
	if rewriteHost == host {
		target.RewritePrefixes = append(target.RewritePrefixes, host+":", sshUser+"@"+host+":")
	}
	return target, nil
}
