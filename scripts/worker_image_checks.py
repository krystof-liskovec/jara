#!/usr/bin/env python3
"""Checks of the worker image itself, without a control plane, credentials
or model calls:

  security    Nothing in the image runs as root, so hostile state planted in
              its volumes (symlinks into root-owned paths) cannot make a start
              change root-owned files.
  toolchains  Two projects use different Node and Go versions at the same
              time through mise, in plain and login shells and inside Codex's
              sandbox; Codex's own launcher is unaffected; the installed
              versions survive recreating the container and work offline.
              Downloads Node and Go, so it takes a few minutes.

    python3 scripts/worker_image_checks.py [security] [toolchains]
"""
import hashlib
import io
import subprocess
import sys
import tarfile
import threading
import uuid

from e2e_support import ROOT

IMAGE = "jara-worker-e2e"
PREFIX = "jara-image-checks-" + uuid.uuid4().hex[:6]
# Root-owned files whose content and ownership a start must never change.
PROTECTED = ["usr/local/bin/jara", "usr/local/bin/codex", "usr/local/bin/claude", "usr/local/bin/mise",
             "usr/local/bin/jara-worker-entrypoint", "etc/jara/worker-image", "etc/mise/config.toml"]


def docker(*args, timeout=120, check=True, binary=False):
    result = subprocess.run(["docker", *args], capture_output=True, timeout=timeout, text=not binary)
    if check and result.returncode:
        raise RuntimeError(f"docker {' '.join(args)}: {result.stdout}\n{result.stderr}")
    return result.stdout if binary else result.stdout.strip()


def agent(container, script, timeout=600, env=()):
    """Runs a shell script as the image's user in container."""
    flags = [f for e in env for f in ("-e", e)]
    return docker("exec", *flags, "-u", "agent", container, "sh", "-ec", script, timeout=timeout)


def protected_files(archive):
    """Owner, mode and SHA-256 of each protected file in a container export."""
    out = {}
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        for name in PROTECTED:
            member = tar.getmember(name)
            data = tar.extractfile(member).read() if member.isfile() else member.linkname.encode()
            out[name] = (member.uid, member.gid, member.mode & 0o7777, hashlib.sha256(data).hexdigest())
    return out


def security():
    user = docker("image", "inspect", "--format", "{{.Config.User}}", IMAGE)
    assert user == "agent", f"the image runs as {user!r}, not agent"
    pristine = f"{PREFIX}-pristine"
    docker("create", "--name", pristine, IMAGE)
    before = protected_files(docker("export", pristine, binary=True))
    assert all(uid == 0 and gid == 0 for uid, gid, _, _ in before.values()), before

    home, state = f"{PREFIX}-home", f"{PREFIX}-state"
    volumes = ["-v", f"{home}:/home/agent", "-v", f"{state}:/var/lib/jara"]
    # An agent's last act before a restart: symlinks from everything Jara and
    # the tools write at start into root-owned places.
    docker("run", "--rm", *volumes, "--entrypoint", "sh", IMAGE, "-ec", """
        rm -rf /home/agent/.ssh /home/agent/.cache /home/agent/.local
        ln -s /usr/local/bin /home/agent/.ssh
        ln -s /usr/local/bin /home/agent/.cache
        ln -s /etc/jara /home/agent/.local
        ln -s /usr/local/bin /var/lib/jara/machine
        ln -s /usr/local/bin/jara /var/lib/jara/versions
        ln -s /etc/mise /var/lib/jara/chat
    """)
    started = f"{PREFIX}-start"
    result = subprocess.run(["docker", "run", "--name", started, *volumes, "--security-opt",
                             f"seccomp={ROOT / 'deploy/seccomp/codex.json'}", "-e", "JARA_JOIN_CODE=jara2.notarealcode",
                             IMAGE], capture_output=True, text=True, timeout=120)
    assert result.returncode != 0, "a start with a code that is not real succeeded"
    after = protected_files(docker("export", started, binary=True))
    assert after == before, f"a start changed root-owned files:\n{before}\n{after}"
    denied = docker("run", "--rm", "--entrypoint", "sh", IMAGE, "-c", "touch /usr/local/bin/x 2>/dev/null && echo written || echo denied")
    assert denied == "denied", "the agent can write into /usr/local/bin"
    print("PASS a start with hostile symlinks in both volumes leaves root-owned files as they were", flush=True)


def toolchains():
    home = f"{PREFIX}-tools"
    seccomp = f"seccomp={ROOT / 'deploy/seccomp/codex.json'}"

    def start():
        return docker("run", "-d", "--name", f"{PREFIX}-tools-{uuid.uuid4().hex[:4]}", "-v", f"{home}:/home/agent",
                      "--security-opt", seccomp, "--entrypoint", "sleep", IMAGE, "infinity")

    container = start()
    projects = {
        # mise.toml names both tools; the other project uses the files its
        # ecosystem knows (.nvmrc, go.mod), which mise reads too.
        "/home/agent/a": ('[tools]\nnode = "20.20.0"\ngo = "1.26.0"\n', "mise.toml", "1.26.0", "v20.20.0", "go1.26.0"),
        "/home/agent/b": ("22.22.0\n", ".nvmrc", "1.27.3", "v22.22.0", "go1.27.3"),
    }
    for path, (tools, tools_file, go_mod, _, _) in projects.items():
        agent(container, f"""
            mkdir -p {path} && cd {path}
            printf '%s' '{tools}' > {tools_file}
            printf 'module jara.test/p\\n\\ngo {go_mod}\\n' > go.mod
            printf 'package main\\nimport "fmt"\\nfunc main() {{ fmt.Println("toolchains-ok") }}\\n' > main.go
        """)
    results, errors = {}, []

    def run_in(path):
        try:
            results[path] = agent(container, f"cd {path} && node --version && go version && go run .", timeout=900)
        except Exception as e:  # reported below
            errors.append(e)

    threads = [threading.Thread(target=run_in, args=(p,)) for p in projects]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    assert not errors, errors
    for path, (_, _, _, node, go) in projects.items():
        out = results[path]
        assert node in out and go in out and "toolchains-ok" in out, out
    print("PASS two projects installed and ran their own Node and Go at the same time", flush=True)

    codex = set()
    for path, (_, _, _, node, go) in projects.items():
        login = agent(container, f"cd {path} && bash -lc 'node --version; go version'")
        assert node in login and go in login, login
        version = agent(container, f"cd {path} && codex --version")
        assert version.startswith("codex-cli "), version
        codex.add(version)
        sandboxed = agent(container, f"cd {path} && git init -q && codex sandbox -c 'sandbox_mode=\"workspace-write\"' -- sh -c 'go build -o built . && ./built'")
        assert "toolchains-ok" in sandboxed, sandboxed
    assert len(codex) == 1, f"Codex's version depends on the project: {codex}"
    print("PASS login shells, Codex's fixed launcher and builds in Codex's sandbox use each project's tools", flush=True)

    docker("rm", "-f", container)
    container = start()
    for path, (_, _, _, node, go) in projects.items():
        versions = agent(container, f"cd {path} && mise exec -- sh -c 'node --version; go version'", env=["MISE_OFFLINE=1"])
        assert node in versions and go in versions, versions
    print("PASS both projects' versions survive recreating the container and work offline", flush=True)


def main():
    checks = sys.argv[1:] or ["security", "toolchains"]
    unknown = set(checks) - {"security", "toolchains"}
    if unknown:
        sys.exit(f"unknown checks: {', '.join(sorted(unknown))}")
    print("building the worker image…", flush=True)
    docker("build", "-q", "-f", str(ROOT / "deploy/worker/Dockerfile"), "-t", IMAGE, str(ROOT), timeout=1800)
    try:
        for check in checks:
            {"security": security, "toolchains": toolchains}[check]()
    finally:
        names = docker("ps", "-aq", "--filter", f"name={PREFIX}", check=False).split()
        if names:
            docker("rm", "-f", *names, check=False)
        volumes = docker("volume", "ls", "-q", "--filter", f"name={PREFIX}", check=False).split()
        if volumes:
            docker("volume", "rm", *volumes, check=False)


if __name__ == "__main__":
    main()
